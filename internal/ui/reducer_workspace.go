// internal/ui/reducer_workspace.go
//
// Workspace-lifecycle reducer for App.Update (Phase 4k).
//
// Owns the nine Update arms that drive workspace activation,
// per-workspace data resolution echoes, and the sidebar / read-state
// refresh paths:
//
//	WorkspaceReadyMsg       - one of the configured workspaces
//	                          finished its initial connect. If
//	                          InitialActive (claimed exactly once),
//	                          activate it: apply theme, push
//	                          channels/users/emoji, open the first
//	                          channel. Always fires an initial
//	                          threads-list fetch.
//	WorkspacesChangedMsg    - the rail's entries changed after
//	                          startup. Replace them, keeping the
//	                          active workspace selected.
//	WorkspaceSwitchedMsg    - user picked a different workspace.
//	                          Tear down per-workspace transient
//	                          state (threads view, edit, selection,
//	                          compose draft), push new channels/users/
//	                          emoji, apply theme, restore the last
//	                          channel viewed for this workspace.
//	ConversationOpenedMsg   - WS event: a conversation just opened.
//	                          Upsert sidebar/finder and refresh mentions.
//	SectionsRefreshedMsg    - cache notice: sidebar sections were
//	                          reorganized. Re-push channel items
//	                          for the active workspace.
//	DMNameResolvedMsg       - DM display-name resolved (im.open
//	                          roundtrip): patch the sidebar entry
//	                          and re-render.
//	UserResolvedMsg         - per-user display-name resolved:
//	                          patch any in-history references in
//	                          both messages pane and thread panel.
//	ChannelResolvedMsg      - channel mention name resolved:
//	                          refresh every pane without joining it.
//	UserExternalMsg         - per-user external/internal flag
//	                          resolved: update the cache + re-push
//	                          SetUserNames so styling refreshes.
//	UserDeactivatedMsg      - a user's deactivated state was observed:
//	                          update the global set and refilter the
//	                          sidebar, finder and autocompletes.
//	ReadStateChangedMsg     - persistent read-state changed in the
//	                          cache: refresh sidebar + workspace rail.
//	CustomEmojisLoadedMsg   - per-workspace emoji list arrived.
//	                          Apply only to the active workspace.
//
// Free reducer (not controller-absorbed): these arms cooperate on
// the sidebar, messagepane, threadPanel, statusbar, channelFinder,
// workspaceRail, compose, threadCompose, threadsView, presence,
// bootstrap, themes, channel-state, and the threads service. No
// single existing controller owns this cross-section.
//
// WorkspaceReadyMsg and WorkspaceSwitchedMsg are extracted into
// reduceWorkspaceReady / reduceWorkspaceSwitched helpers to keep
// the dispatch switch readable. The two arms share substantial
// activation logic (theme apply, channels push, threads fetch);
// deduplication is deliberately NOT attempted in this commit
// (Phase 4 is behavior-preserving refactoring, not algorithmic
// changes). A follow-up could extract a shared
// activateWorkspace helper.
package ui

import (
	"maps"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/ui/sidebar"
)

var reduceWorkspace reducerFunc = func(a *App, msg tea.Msg) (tea.Cmd, bool) {
	switch m := msg.(type) {
	case WorkspaceReadyMsg:
		return reduceWorkspaceReady(a, m), true

	case WorkspaceSwitchedMsg:
		return reduceWorkspaceSwitched(a, m), true

	case WorkspacesChangedMsg:
		a.SetWorkspaces(m.Items)
		a.workspaceRail.SelectByID(a.activeTeamID)
		// The rail's dots and the title's "+N" count workspaces.
		a.notifyReadStateChanged()
		return nil, true

	case ConversationOpenedMsg:
		if m.TeamID == a.activeTeamID {
			a.sidebar.UpsertItem(m.Item)
			a.SetChannels(a.sidebar.Items())
			// FinderItem is populated by today's one sender
			// (cmd/slk's rtmEventHandler); guard against a future
			// sender that forgets to set it, which would otherwise
			// silently append an ID: "" row to the finder.
			if m.FinderItem.ID != "" {
				a.channelFinder.Upsert(m.FinderItem)
			}
			// The row can name the peer of the conversation on screen
			// after its deactivation arrived (addConversation sends
			// that first).
			a.syncComposeDisabled("conversation_opened")
			return a.dropInsertIfComposeDisabled(), true
		}
		// Inactive-workspace events update WorkspaceContext.Channels
		// and FinderItems from the rtmEventHandler in cmd/slk;
		// App.Update only mutates the active workspace's UI models.
		return nil, true

	case ChannelFinderItemUpdatedMsg:
		if m.Item.ID != "" {
			a.channelFinder.Upsert(m.Item)
			a.presence.syncChannelHeaders(a)
		}
		return nil, true

	case SectionsRefreshedMsg:
		if m.TeamID == a.activeTeamID {
			a.SetChannels(m.Channels)
			// The new list carries new IsMuted flags, and "(N)",
			// $SLK_UNREAD and the rail derive from those, not just
			// the sidebar's dots. SetChannels only swaps the items;
			// without this a channel muted while unread lost its
			// sidebar dot but stayed counted in the title until the
			// next read-state event.
			a.notifyReadStateChanged()
		}
		// Inactive-workspace events have already updated the
		// WorkspaceContext.Channels in cmd/slk; App.Update only
		// mutates the active sidebar.
		return nil, true

	case DMNameResolvedMsg:
		items := a.sidebar.Items()
		for i := range items {
			if items[i].ID != m.ChannelID {
				continue
			}
			items[i].Name = m.DisplayName
			if m.IsBot && items[i].Type == "dm" {
				items[i].Type = "app"
			}
			break
		}
		a.SetChannels(items)
		return nil, true

	case ChannelResolvedMsg:
		if m.TeamID != a.activeTeamID {
			return nil, true
		}
		name := m.Name
		// Sidebar names are authoritative for joined conversations, even
		// if a delayed lookup returns an older cached name.
		for _, ch := range a.sidebar.Items() {
			if ch.ID == m.ChannelID && ch.Name != "" {
				name = ch.Name
				break
			}
		}
		if cur, ok := a.channelNames[m.ChannelID]; ok && cur == name {
			return nil, true
		}
		names := maps.Clone(a.channelNames)
		if names == nil {
			names = make(map[string]string, 1)
		}
		names[m.ChannelID] = name
		a.setChannelNames(names)
		return nil, true

	case UserResolvedMsg:
		if m.TeamID != a.activeTeamID {
			return nil, true
		}
		// SetUserNames hands every pane this one map, so check and
		// write it here, once: a pane can't tell from the map whether
		// it has applied a name another pane already wrote. Each pane's
		// PatchUserName always applies.
		if a.userNames == nil {
			a.userNames = map[string]string{}
		}
		nameSame := false
		if cur, ok := a.userNames[m.UserID]; ok && cur == m.DisplayName {
			nameSame = true
		}
		handleSame := m.Username == "" || a.userHandles[m.UserID] == m.Username
		if nameSame && handleSame {
			return nil, true
		}
		if !nameSame {
			a.userNames[m.UserID] = m.DisplayName
			for _, mp := range a.allWinModels() {
				mp.PatchUserName(m.UserID, m.DisplayName)
			}
			a.threadPanel.PatchUserName(m.UserID, m.DisplayName)
			a.threadsView.PatchUserName(m.UserID, m.DisplayName)
			a.activityView.PatchUserName(m.UserID, m.DisplayName)
		}
		if !handleSame {
			if a.userHandles == nil {
				a.userHandles = map[string]string{}
			}
			a.userHandles[m.UserID] = m.Username
		}
		// The mention picker holds its own copy of the user list; a name
		// or handle learned after the workspace snapshot must be
		// searchable now, not only after the next switch.
		a.publishMentionUsers()
		// IsBot affects DM channel-type classification, but that's
		// orchestrated by DMNameResolvedMsg; this handler is only
		// the in-history name patch. IsBot is carried for forward
		// compatibility but not consumed here.
		return nil, true

	case UserExternalMsg:
		if m.TeamID != a.activeTeamID {
			return nil, true
		}
		if a.externalUsers == nil {
			a.externalUsers = map[string]bool{}
		}
		if m.IsExternal {
			a.externalUsers[m.UserID] = true
		} else {
			delete(a.externalUsers, m.UserID)
		}
		if len(a.userNames) > 0 {
			a.SetUserNames(a.userNames)
		}
		return nil, true

	case UserDeactivatedMsg:
		// Global, so no TeamID check: the account is deactivated in every
		// workspace and each one's view is refiltered.
		a.setUserDeactivated(m.UserID, m.Deactivated, m.Seq)
		return a.dropInsertIfComposeDisabled(), true

	case ReadStateChangedMsg:
		_ = m
		// Persistent read state changed in the cache. Invalidate
		// the sidebar and refresh the workspace rail so both
		// re-read from the DB.
		a.notifyReadStateChanged()
		return nil, true

	case CustomEmojisLoadedMsg:
		if m.TeamID == a.activeTeamID {
			a.SetCustomEmoji(m.CustomEmoji)
		}
		return nil, true

	case UserGroupsLoadedMsg:
		if m.TeamID == a.activeTeamID {
			a.SetUserGroups(m.UserGroups)
			a.SetSelfUserGroups(m.SelfUserGroups)
		}
		return nil, true
	}
	return nil, false
}

// reduceWorkspaceReady handles WorkspaceReadyMsg. Extracted from
// the reduceWorkspace dispatch switch because the arm is ~60 lines
// (InitialActive activation branch alone is ~50).
func reduceWorkspaceReady(a *App, m WorkspaceReadyMsg) tea.Cmd {
	a.bootstrap.MarkReady(m.TeamName)
	if m.Domain != "" {
		a.workspaceDomains[m.TeamID] = m.Domain
	}
	a.permalinkDomains[m.TeamID] = append([]string(nil), m.PermalinkDomains...)
	a.workspaceEnterprise[m.TeamID] = m.EnterpriseID
	a.workspaceGridMember[m.TeamID] = m.GridMember
	var batch []tea.Cmd
	// Only the workspace flagged InitialActive auto-claims active
	// state. main.go computes this deterministically
	// (default_workspace match, else first to connect) so two
	// simultaneous WorkspaceReadyMsgs can no longer race on
	// (activeChannelID == "") and both claim. ClaimInitialActive
	// is a defensive one-shot guard against any future bug that
	// delivers InitialActive=true twice.
	if m.InitialActive && a.bootstrap.ClaimInitialActive() {
		a.invalidateTodos()
		a.view = ViewChannels
		a.sidebar.ClearActiveView()
		a.threadsView.SetSummaries(nil)
		a.sidebar.SetThreadsUnreadCount(0)
		a.draftsView.SetRows(nil)
		a.sidebar.SetDraftsCount(len(a.drafts.rows[m.TeamID]))
		a.activityView.SetItems(nil)
		a.activityView.SetBodies(nil)
		// Same as the switch arm: the workspace's stored activity
		// total, which connectWorkspace sent (or a
		// badge_counts_updated event set) before this landed.
		a.sidebar.SetActivityUnreadCount(a.activityBadgeTotals[m.TeamID])
		a.lastOpenedChannelID = ""
		a.lastOpenedThreadTS = ""
		// Apply the resolved theme for the initial active
		// workspace. Without this, per-workspace themes silently
		// revert to the global default on startup until the user
		// manually switches workspaces.
		if m.Theme != "" {
			a.applyTheme(m.Theme)
		}
		if m.SidebarWidth != 0 {
			a.sidebar.SetWidth(m.SidebarWidth)
		}
		a.threadWidth = m.ThreadWidth
		a.sidebar.SetSectionsProvider(m.SectionsProvider)
		a.sidebar.SetSectionDefaults(m.SectionDefaults)
		a.setSlackChannelSort(m.ChannelSort, m.BoostUnreads)
		// Before the lists below, so they are filtered on first build.
		a.SetDeactivatedUsers(m.DeactivatedUsers, m.DeactivatedSeq)
		a.setChannels(m.Channels, m.ChannelNames)
		wsName := m.TeamName
		if n := a.workspaceRail.NameByID(m.TeamID); n != "" {
			wsName = n
		}
		a.channelFinder.SetWorkspaceName(wsName)
		a.channelFinder.SetItems(m.FinderItems)
		// SetExternalUsers re-pushes user-names; calling
		// SetUserNames last is the canonical state.
		a.SetExternalUsers(m.ExternalUsers)
		a.userHandles = m.UserHandles
		a.SetUserNames(m.UserNames)
		batch = append(batch, a.presence.SetPeers(a, m.UserStatuses))
		a.SetCustomEmoji(m.CustomEmoji)
		a.SetUserGroups(m.UserGroups)
		a.SetSelfUserGroups(m.SelfUserGroups)
		// Route through the setter so messagepane/threadPanel also learn
		// the current user — production never calls SetCurrentUserID
		// otherwise, which would leave live self-reactions unstyled.
		a.SetCurrentUserID(m.UserID)
		if a.activeTeamID != m.TeamID {
			a.typing.clearWorkspaceActivity()
		}
		a.activeTeamID = m.TeamID
		// The back-jump slot is not per-workspace: it holds the latest
		// departure, which is meaningless once the workspace changes.
		a.backJump = nil
		pres, dndEnabled, dndEnd, _ := a.presence.Status(a.activeTeamID)
		a.statusbar.SetStatus(pres, dndEnabled, dndEnd)
		a.statusbar.SetCustomStatus(a.presence.CustomStatus(a.currentUserID))
		a.workspaceRail.SelectByID(m.TeamID)
		a.syncStatusWorkspace()
		if len(m.Channels) > 0 {
			// Open the configured default_channel, else restore the
			// last-visited channel across restarts (persisted in
			// channel_visits). Falls back to the first sidebar entry when
			// neither matches a channel in the sidebar.
			target := m.Channels[0]
			if ch, ok := defaultChannelTarget(m.Channels, m.FinderItems, m.DefaultChannel); ok {
				target = ch
			} else if m.LastChannelID != "" {
				for _, ch := range m.Channels {
					if ch.ID == m.LastChannelID {
						target = ch
						break
					}
				}
			}
			a.sidebar.SelectByID(target.ID)
			a.messagepane.SetLoading(true)
			a.messagepane.SetMessages(nil)
			batch = append(batch, spinnerTickCmd())
			batch = append(batch, func() tea.Msg {
				return ChannelSelectedMsg{ID: target.ID, Name: target.Name, Type: target.Type}
			})
		}
		// Prime the sidebar Activity badge on connect (the feed is a
		// network call scoped to the active workspace, so — unlike the
		// per-workspace threads fetch below — fire it only for the one
		// workspace that just became active).
		batch = append(batch, a.fetchActivity(m.TeamID))
		// Same reasoning as the switch arm: reload now that this
		// workspace is active, so restore/vanish-clear apply.
		batch = append(batch, a.loadDraftsCmd(m.TeamID))
	}
	// Initial threads-list fetch fires for every workspace as it
	// becomes ready; the result is gated by ThreadsListLoadedMsg's
	// TeamID == activeTeamID check, so background fetches are
	// dropped without affecting the active sidebar.
	threads := a.threads
	team := ids.TeamID(m.TeamID)
	batch = append(batch, func() tea.Msg { return threads.ListFetch(team) })
	// Boot is also the subscription sync's primary trigger: the socket
	// replays nothing, so after any offline gap (app closed, laptop
	// asleep) the cached thread_subscriptions table is stale and only
	// subscriptions.thread.getView reconciles it. Fires for EVERY
	// workspace, not just the active one — the reducer stays dumb;
	// the main-package gate collapses this to one throttled, staggered
	// network sweep per workspace.
	batch = append(batch, func() tea.Msg {
		threads.EnsureSubscriptions(team)
		return nil
	})
	// The rail reader keeps a workspace's cached dot until the router
	// knows the workspace, so last session's dots survive boot. Now
	// that this one is connected the answer can change -- a cached dot
	// held up only by muted or unlisted channels should go dark -- and
	// nothing else recomputes it until some read-state event happens
	// to arrive. connectWorkspace has already written the workspace's
	// authoritative counts, so recompute here, for every workspace
	// that becomes ready, not only the initial active one.
	a.notifyReadStateChanged()
	return tea.Batch(batch...)
}

// reduceWorkspaceSwitched handles WorkspaceSwitchedMsg. Extracted
// from the reduceWorkspace dispatch switch because the arm is ~87
// lines (tears down per-workspace transient state, applies new
// data, restores last-viewed channel).
func reduceWorkspaceSwitched(a *App, m WorkspaceSwitchedMsg) tea.Cmd {
	if a.compose.Uploading() || a.threadCompose.Uploading() {
		// This switch is refused. Drop the permalink only when it is
		// the one that asked for this switch; a newer paste stays.
		if p := a.pendingFinderPermalink; p != nil && m.FinderPermalinkSeq != 0 && m.FinderPermalinkSeq == p.seq {
			a.clearFinderPermalink()
		}
		return toastWithClear(a, "Upload in progress", 2*time.Second)
	}
	if a.userProfile.IsVisible() {
		a.userProfile.Close()
		if a.mode == ModeUserProfile {
			a.SetMode(ModeNormal)
		}
	}
	if m.Domain != "" {
		a.workspaceDomains[m.TeamID] = m.Domain
	}
	a.permalinkDomains[m.TeamID] = append([]string(nil), m.PermalinkDomains...)
	a.workspaceEnterprise[m.TeamID] = m.EnterpriseID
	a.workspaceGridMember[m.TeamID] = m.GridMember
	// Remember which channel we were on in the workspace we're
	// leaving so that switching back lands the user on the same
	// channel rather than always snapping to the sidebar's first
	// entry.
	if a.activeTeamID != "" && a.activeChannelID != "" && a.activeTeamID != m.TeamID {
		a.lastChannelByTeam[a.activeTeamID] = a.activeChannelID
		// Leaving the workspace is a departure from its current
		// history entry; record the position before the teardown
		// below clears the selections.
		a.navHistory.UpdateCurrent(a.activeTeamID, a.currentPosition())
	}
	if a.activeTeamID != "" && a.activeTeamID != m.TeamID {
		// Before setChannels/SetUserNames below replace the composers'
		// mention data with the incoming workspace's, remember the
		// outgoing workspace's unsynced slots translated with its own
		// names, so draft sync can still save them correctly while this
		// other workspace is active (see draftWire).
		a.rememberDraftWire(a.activeTeamID)
	}
	a.cancelEdit()
	// Detach the main composer from the outgoing workspace's channel
	// so its draft (text + attachments) is keyed and preserved rather
	// than carried into the new workspace. CloseThread below detaches
	// the thread composer; the queued ChannelSelectedMsg for the new
	// workspace rebinds the main composer once activeTeamID is set.
	a.compose.SetDraftContext("", "", "")
	// Always land in ViewChannels and drop any per-workspace
	// threads-view state so stale summaries / unread badges from
	// the previous workspace can't leak in. The sidebar cursor is
	// moved to the restored channel below (after SetChannels);
	// only fall back to the Threads row when the new workspace
	// has no channels at all.
	a.view = ViewChannels
	a.sidebar.ClearActiveView()
	a.threadsView.SetSummaries(nil)
	a.sidebar.SetThreadsUnreadCount(0)
	a.draftsView.SetRows(nil)
	a.sidebar.SetDraftsCount(len(a.drafts.rows[m.TeamID]))
	a.activityView.SetItems(nil)
	a.activityView.SetBodies(nil)
	// The incoming workspace's badge is its stored activity total, not
	// zero: the boot counts call (or badge_counts_updated since) left
	// the real number in activityBadgeTotals. A workspace with no entry
	// - a grid-restricted member - keeps zero.
	a.sidebar.SetActivityUnreadCount(a.activityBadgeTotals[m.TeamID])
	a.lastOpenedChannelID = ""
	a.lastOpenedThreadTS = ""
	a.CloseThread()
	if a.activeTeamID != m.TeamID {
		a.compose.SetActiveChannel("")
		a.memberships.ClearInactive()
		a.compose.ClearDraftViews()
	}
	a.clearSelections()
	// The window tree + per-window models are per-workspace state:
	// collapse to a single empty window so no leaf carries a
	// cross-workspace channel. The queued ChannelSelectedMsg for
	// this workspace re-populates it.
	a.resetWindowTree()
	a.unreadChannelIDs = nil
	a.pendingThreadMark.unreadTS = ""
	// Note: the outgoing workspace's composer draft was detached above
	// (SetDraftContext) rather than Reset, so the saved text +
	// attachments survive a switch back.
	a.statusbar.SetSyncing(false) // defensive: don't carry stale sync state across workspaces
	// resetWindowTree replaced the pane with a fresh empty model;
	// the queued ChannelSelectedMsg below paints it via the
	// three-tier dispatch. For empty workspaces (no Channels) the
	// pane's empty state is confirmed in the else branch below.
	a.resetActionPrompts()
	a.invalidateTodos()
	a.closeChannelInfo()
	a.SetMode(ModeNormal)
	a.compose.Blur()
	a.sidebar.SetSectionsProvider(m.SectionsProvider)
	a.sidebar.SetSectionDefaults(m.SectionDefaults)
	a.setSlackChannelSort(m.ChannelSort, m.BoostUnreads)
	// Forget the previous workspace's live DM presence before loading
	// the new one, so its cache-seeded item presence isn't overwritten
	// by a stale peer from the workspace we're leaving. The new
	// workspace's own presence_change events repopulate it.
	a.sidebar.ResetPresence()
	// Before the lists below, so they are filtered on first build.
	a.SetDeactivatedUsers(m.DeactivatedUsers, m.DeactivatedSeq)
	a.setChannels(m.Channels, m.ChannelNames)
	wsName := m.TeamName
	if n := a.workspaceRail.NameByID(m.TeamID); n != "" {
		wsName = n
	}
	a.channelFinder.SetWorkspaceName(wsName)
	a.channelFinder.SetItems(m.FinderItems)
	// SetExternalUsers re-pushes user-names; calling SetUserNames
	// last is the canonical state.
	a.SetExternalUsers(m.ExternalUsers)
	a.userHandles = m.UserHandles
	a.SetUserNames(m.UserNames)
	a.SetCustomEmoji(m.CustomEmoji)
	a.SetUserGroups(m.UserGroups)
	a.SetSelfUserGroups(m.SelfUserGroups)
	// Route through the setter so messagepane/threadPanel also learn the
	// current user (see WorkspaceReadyMsg above).
	a.SetCurrentUserID(m.UserID)
	if a.activeTeamID != m.TeamID {
		a.typing.clearWorkspaceActivity()
	}
	a.activeTeamID = m.TeamID
	// The back-jump slot is not per-workspace: clear it on switch (see
	// WorkspaceReadyMsg).
	a.backJump = nil
	pres, dndEnabled, dndEnd, _ := a.presence.Status(a.activeTeamID)
	a.statusbar.SetStatus(pres, dndEnabled, dndEnd)
	// Apply per-workspace theme. Must run on Update goroutine so
	// applyTheme's cache invalidations and style refreshes take
	// effect on the next render.
	if m.Theme != "" {
		a.applyTheme(m.Theme)
	}
	if m.SidebarWidth != 0 {
		a.sidebar.SetWidth(m.SidebarWidth)
	}
	a.threadWidth = m.ThreadWidth
	a.resize = paneResize{} // a drag belongs to the workspace it started in
	a.workspaceRail.SelectByID(m.TeamID)
	a.syncStatusWorkspace()

	var batch []tea.Cmd
	// After resetWindowTree above, so the fresh panes get the statuses.
	// Must run before SetCustomStatus below: self-status is read from
	// this same peers store, so it has to be seeded for the new
	// workspace first.
	batch = append(batch, a.presence.SetPeers(a, m.UserStatuses))
	a.statusbar.SetCustomStatus(a.presence.CustomStatus(a.currentUserID))
	// A permalink from the finder that targeted this workspace
	// navigates now that its channels are on screen. routeLink is
	// the same path o uses. When the channel resolves, that jump
	// replaces the last-channel restore; when it does not, the
	// browser fallback still runs and the last channel opens.
	navCmd, navigated := a.takeFinderPermalink(m.TeamID, m.FinderPermalinkSeq)
	if navCmd != nil {
		batch = append(batch, navCmd)
	}
	// Restore the last-viewed channel for this workspace if we
	// have one and it still exists; otherwise (first visit this
	// session, or that channel is gone) open the configured
	// default_channel, else the first channel in the sidebar. Move
	// the sidebar cursor to that channel as well so the highlight
	// matches the messages pane. Skipped when the permalink above
	// already chose a channel.
	if !navigated {
		if len(m.Channels) > 0 {
			target, found := m.Channels[0], false
			if savedID := a.lastChannelByTeam[m.TeamID]; savedID != "" {
				for _, ch := range m.Channels {
					if ch.ID == savedID {
						target, found = ch, true
						break
					}
				}
			}
			if !found {
				if ch, ok := defaultChannelTarget(m.Channels, m.FinderItems, m.DefaultChannel); ok {
					target = ch
				}
			}
			a.sidebar.SelectByID(target.ID)
			// Enter in the rail with enter_keeps_focus left focus there.
			keep := m.KeepFocus
			batch = append(batch, func() tea.Msg {
				return ChannelSelectedMsg{ID: target.ID, Name: target.Name, Type: target.Type, KeepFocus: keep}
			})
		} else {
			a.sidebar.SelectThreadsRow()
			a.messagepane.SetLoading(false)
			a.messagepane.SetMessages(nil)
		}
	}
	// Kick off an initial threads-list fetch so the sidebar
	// Threads row badge populates before the user opens the view.
	threads := a.threads
	team := ids.TeamID(m.TeamID)
	batch = append(batch, func() tea.Msg { return threads.ListFetch(team) })
	// Refresh the Activity badge for the newly-active workspace too.
	batch = append(batch, a.fetchActivity(m.TeamID))
	// Must run after ResetPresence and a.activeTeamID above, so its
	// UserDNDChangeMsg result isn't wiped or dropped as stale.
	if m.RefreshPeerDND != nil {
		batch = append(batch, m.RefreshPeerDND)
	}
	// Same ordering reason: names it reports as UserResolvedMsg are
	// dropped unless m.TeamID is already active.
	if m.AfterSwitch != nil {
		batch = append(batch, m.AfterSwitch)
	}
	// Reload this workspace's drafts now that it is active: restore and
	// vanish-clear only run for the active workspace's list
	// (reduceDraftsLoaded), so a list that arrived while this one was
	// in the background never applied. nil when sync is off.
	batch = append(batch, a.loadDraftsCmd(m.TeamID))
	return tea.Batch(batch...)
}

// defaultChannelTarget is the sidebar row for the workspace's configured
// default_channel. The name is matched by matchChannelByName over the
// finder rows, the user's own conversations (Synthetic rows never
// match); a channel the sidebar does not show is no target. An empty
// name never matches.
func defaultChannelTarget(channels []sidebar.ChannelItem, finder []core.ChannelFinderItem, name string) (sidebar.ChannelItem, bool) {
	if name == "" {
		return sidebar.ChannelItem{}, false
	}
	it, ok := matchChannelByName(finder, name)
	if !ok {
		return sidebar.ChannelItem{}, false
	}
	for _, ch := range channels {
		if ch.ID == it.ID {
			return ch, true
		}
	}
	return sidebar.ChannelItem{}, false
}
