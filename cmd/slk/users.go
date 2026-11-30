package main

import (
	tea "charm.land/bubbletea/v2"
	"github.com/gammons/slk/internal/avatar"
	"github.com/gammons/slk/internal/cache"
	"github.com/gammons/slk/internal/core"
	slackclient "github.com/gammons/slk/internal/slack"
	"github.com/gammons/slk/internal/slack/edge"
	"github.com/gammons/slk/internal/ui"
	"github.com/slack-go/slack"
)

// lookupUserCached returns the display name for userID using only
// local sources: the in-memory name store and the cached users
// table. Never hits the network and never records the result —
// resolveUserCached is the memoizing variant. Returns ("", false)
// when the user is unknown.
func lookupUserCached(userID string, userNames *userNameStore, db *cache.DB) (string, bool) {
	if userID == "" {
		return "", false
	}
	if name, ok := userNames.Get(userID); ok && name != "" {
		return name, true
	}
	if db != nil {
		if u, err := db.GetUser(userID); err == nil {
			name := u.DisplayName
			if name == "" {
				name = u.Name
			}
			if name != "" {
				return name, true
			}
		}
	}
	return "", false
}

// resolveUserCached is lookupUserCached plus memoization: a DB hit is
// recorded in the store so subsequent lookups skip SQLite. Safe from
// any goroutine (the store is locked). Recording it is also how the
// name reaches the UI, if the UI has not seen it: the store reports
// new names (see userNameStore). Returns ("", false) when the user is
// unknown — caller is expected to fall back to userID-as-name and
// enqueue an async lookup via wctx.UserResolver.Request.
func resolveUserCached(userID string, userNames *userNameStore, db *cache.DB) (string, bool) {
	name, ok := lookupUserCached(userID, userNames, db)
	if ok {
		userNames.Set(userID, name)
	}
	return name, ok
}

// resolveUser ensures we have the display name and avatar for a user.
// If the user is unknown, fetches their profile from Slack on demand.
// Returns the resolved display name (or the userID as a fallback) and a
// boolean indicating whether the user is a Slack app or bot. The bool
// is best-effort: if the user was already in the userNames cache and
// the avatar lookup hasn't fired, we don't have a fresh IsBot signal
// and return false. Callers that care (the unresolved-DM goroutine)
// only invoke resolveUser for users not yet in the cache, so the
// fast-path miss is irrelevant for them.
//
// Runs on the DM-sweep goroutine. A name fetched from the network is
// recorded in the store (which reports it to the UI once notifying) and
// also sent as UserResolvedMsg directly, so the sweep works before the
// store's notifier is installed.
func resolveUser(client *slackclient.Client, userID string, userNames *userNameStore, db *cache.DB, avatarCache *avatar.Cache, send func(tea.Msg)) (string, bool) {
	if name, ok := userNames.Get(userID); ok {
		// Check if avatar is also cached
		if avatarCache.Get(userID) == "" {
			// Have name but no avatar — try to fetch profile for avatar URL
			if u, err := client.GetUserProfile(userID); err == nil {
				isBot := u.IsBot || u.IsAppUser
				isExternal := u.TeamID != "" && u.TeamID != client.TeamID()
				avatarCache.Preload(userID, u.Profile.Image32)
				wasDeleted := knownDeleted(db, userID)
				db.UpsertUser(cache.User{
					ID:          userID,
					WorkspaceID: client.TeamID(),
					HomeTeamID:  u.TeamID,
					Name:        u.Name,
					DisplayName: name,
					AvatarURL:   u.Profile.Image32,
					Presence:    "away",
					IsBot:       isBot,
					Deleted:     u.Deleted,
					IsExternal:  isExternal,
				})
				announceUserDeleted(send, userID, wasDeleted, u.Deleted)
				// UpsertUser doesn't touch status on an existing row.
				applyProfileStatus(client.TeamID(), userID, u, db, send)
				return name, isBot
			}
		}
		return name, false
	}
	// Unknown user — fetch profile
	if u, err := client.GetUserProfile(userID); err == nil {
		name := u.Profile.DisplayName
		if name == "" {
			name = u.RealName
		}
		if name == "" {
			name = u.Name
		}
		isBot := u.IsBot || u.IsAppUser
		isExternal := u.TeamID != "" && u.TeamID != client.TeamID()
		userNames.Set(userID, name)
		avatarCache.Preload(userID, u.Profile.Image32)
		wasDeleted := knownDeleted(db, userID)
		db.UpsertUser(cache.User{
			ID:          userID,
			WorkspaceID: client.TeamID(),
			HomeTeamID:  u.TeamID,
			Name:        u.Name,
			DisplayName: name,
			AvatarURL:   u.Profile.Image32,
			Presence:    "away",
			IsBot:       isBot,
			Deleted:     u.Deleted,
			IsExternal:  isExternal,
		})
		announceUserDeleted(send, userID, wasDeleted, u.Deleted)
		applyProfileStatus(client.TeamID(), userID, u, db, send)
		if send != nil {
			send(ui.UserResolvedMsg{
				TeamID:      client.TeamID(),
				UserID:      userID,
				DisplayName: name,
				Username:    u.Name,
				IsBot:       isBot,
			})
		}
		return name, isBot
	}
	return userID, false
}

// resolveDMNames resolves the display names of unresolved DM
// counterparties, one edge users/info batch for the whole sweep, with
// the per-user resolveUser loop as the fallback for ids edge did not
// return. Batched because the sweep is the dominant cold-boot
// users.info source: one synchronous GetUserProfile per unresolved DM,
// measured at ~100 calls on a two-workspace cold boot and 282 in a
// full Grid session. The mapping to channel ids is why this cannot go
// through UserResolver.Request: DMNameResolvedMsg renames the sidebar
// row and re-buckets app DMs, while UserResolvedMsg only patches
// in-history names.
func resolveDMNames(wctx *WorkspaceContext, db *cache.DB, avatarCache *avatar.Cache, send func(tea.Msg)) {
	dmIDs := make([]string, 0, len(wctx.UnresolvedDMs))
	for _, dm := range wctx.UnresolvedDMs {
		dmIDs = append(dmIDs, dm.UserID)
	}
	byEdge := make(map[string]edge.User)
	for _, u := range wctx.UserResolver.ResolveNow(dmIDs) {
		byEdge[u.ID] = u
	}
	for _, dm := range wctx.UnresolvedDMs {
		if u, ok := byEdge[dm.UserID]; ok {
			name := u.Profile.DisplayName
			if name == "" {
				name = u.Profile.RealName
			}
			if name == "" {
				name = u.Name
			}
			if name != "" {
				// edge users/info carries no is_app_user: a Slack app's DM
				// resolved here may bucket as "dm" rather than "app" until
				// something else classifies it. No capture shows that
				// field on this endpoint, so none is invented; the
				// per-user fallback below classifies the ids edge missed.
				if u.IsBot {
					wctx.MarkBotUser(dm.UserID)
				}
				if send != nil {
					send(ui.DMNameResolvedMsg{
						ChannelID:   dm.ChannelID,
						DisplayName: name,
						IsBot:       u.IsBot,
					})
				}
				continue
			}
			// An edge record with all three name fields empty is no
			// resolution at all — and applyEdgeUser has already
			// upserted its empty-DisplayName row. Fall through to the per-user
			// path, which re-fetches and repairs the row.
		}
		resolved, isBot := resolveUser(wctx.Client, dm.UserID, wctx.UserNames, db, avatarCache, send)
		if isBot {
			wctx.MarkBotUser(dm.UserID)
		}
		if resolved != dm.UserID {
			wctx.UserResolver.queueResolvedPeer(dm.UserID)
			if send != nil {
				send(ui.DMNameResolvedMsg{
					ChannelID:   dm.ChannelID,
					DisplayName: resolved,
					IsBot:       isBot,
				})
			}
		}
	}
}

// resolveHuddleUsers makes the names of a huddle's starter and participants
// reach the UI: nothing else asks for them (they are neither the message's
// author nor a mention). Each is resolved from local sources, which records
// it in the store for the UI; an unknown one is requested through request
// (nil skips that). Returns room so it can wrap a struct field.
func resolveHuddleUsers(room *core.HuddleRoom, userNames *userNameStore, db *cache.DB, request func(userID string)) *core.HuddleRoom {
	if room == nil {
		return nil
	}
	for _, id := range append([]string{room.CreatedBy}, room.Participants...) {
		if id == "" {
			continue
		}
		if _, ok := resolveUserCached(id, userNames, db); !ok && request != nil {
			request(id)
		}
	}
	return room
}

// userRequesterFor returns the lazy user lookup of the workspace teamID, or
// nil when that workspace is not connected. A fetch belongs to one
// workspace whichever is active when its result is converted, so a name
// must be requested on that workspace's resolver, not the active one.
func userRequesterFor(router *workspaceRouter, teamID string) func(string) {
	if router == nil || teamID == "" {
		return nil
	}
	if wctx := router.ByID(teamID); wctx != nil && wctx.UserResolver != nil {
		return wctx.UserResolver.Request
	}
	return nil
}

// messageAuthor resolves the display identity for a fetched message.
// Human messages carry a `user` ID, resolved (and lazily fetched) the
// usual way. Bot messages (bot_message) have an empty `user` and only a
// `bot_id` + `username`; those are keyed on core.BotAuthorID, use the message's
// username for the name, and enqueue a bots.info lookup for the avatar
// (and a name fallback). The returned userID is what both the cache row
// and the MessageItem are keyed on so the avatar pipeline can attach.
func messageAuthor(m slack.Message, userNames *userNameStore, db *cache.DB, router *workspaceRouter) (userID, userName string) {
	if m.User != "" {
		name, ok := resolveUserCached(m.User, userNames, db)
		if !ok {
			name = m.User
			if router != nil {
				if wctx := router.Active(); wctx != nil && wctx.UserResolver != nil {
					wctx.UserResolver.Request(m.User)
				}
			}
		}
		return m.User, name
	}
	if m.BotID != "" {
		name := m.Username
		if name == "" {
			if cached, ok := resolveUserCached(core.BotAuthorID(m.BotID, m.Username), userNames, db); ok {
				name = cached
			} else {
				name = m.BotID
			}
		}
		if router != nil {
			if wctx := router.Active(); wctx != nil && wctx.UserResolver != nil {
				wctx.UserResolver.RequestBot(m.BotID, m.Username)
			}
		}
		return core.BotAuthorID(m.BotID, m.Username), name
	}
	return m.User, m.User
}

// userIDHandles returns user ID -> Slack handle for every cached user,
// across workspaces. The @ picker matches handles as well as display
// names, and a Grid user's row is stored under the workspace that first
// cached it, so a per-workspace query would miss members met elsewhere.
func userIDHandles(db *cache.DB) map[string]string {
	if db == nil {
		return nil
	}
	handles, err := db.UserIDHandles()
	if err != nil {
		return nil
	}
	return handles
}
