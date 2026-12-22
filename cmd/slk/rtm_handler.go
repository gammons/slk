package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/gammons/slk/internal/cache"
	"github.com/gammons/slk/internal/config"
	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/debuglog"
	"github.com/gammons/slk/internal/notify"
	slackclient "github.com/gammons/slk/internal/slack"
	"github.com/gammons/slk/internal/ui"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/sidebar"
	"github.com/slack-go/slack"
)

// rtmEventHandler bridges WebSocket events into bubbletea messages via p.Send()
// and caches all incoming messages to the SQLite database.
type rtmEventHandler struct {
	// program is the running *tea.Program, narrowed to teaSender so
	// tests can capture what the handler dispatches.
	program          teaSender
	userNames        *userNameStore
	tsFormat         string
	db               *cache.DB
	workspaceID      string
	connected        bool
	sectionRefreshAt time.Time
	isActive         func() bool

	// Notifications
	notifier        *notify.Notifier
	notifyCfg       config.Notifications
	currentUserID   string
	channelNames    map[string]string
	channelTypes    map[string]string
	workspaceName   string
	activeChannelID func() string

	// suppressed reports whether a message by authorID (messageAuthor's
	// answer: the user, else the bot ID) in channelID is hidden by one
	// of this workspace's rules (suppressStore.Hides). A hidden message
	// is cached but neither notifies nor marks its channel unread. nil
	// hides nothing.
	suppressed func(channelID, authorID string) bool

	// cfg is the loaded user config; used by OnConversationOpened to
	// resolve sidebar section + section order via buildChannelItem.
	cfg config.Config

	// Back-reference for self-presence/DND state mutation.
	wsCtx *WorkspaceContext

	// emojiLister refetches emoji.list for an emoji_changed event that
	// can't be applied as a delta.
	emojiLister customEmojiLister
	// gridSiblings returns the workspace IDs of every session on this
	// handler's Enterprise Grid, its own included; empty off a grid.
	// OnMessage consults it only to tell whether this session is on a
	// grid with another one: the rail refresh it sends is a single
	// ReadStateChangedMsg whose receiver refreshes every workspace's
	// dot, so the sibling list itself is never fanned out over.
	gridSiblings func() []string

	// starWake is the shared pending-events wake channel: the star
	// queue below and the user resolver's resolved-peer queue both
	// signal it, and PendingEvents hands it to the client's dispatcher
	// so OnPendingEvents drains both on the serialized event owner.
	// Nil in tests constructed without wiring, which disables the wake
	// (the dispatcher treats a nil channel as no pending handler).
	// starMu guards starApplies, the queued star-state changes a
	// successful stars.add / stars.remove hands over from the command
	// goroutine: the rows it updates (wsCtx.Channels) belong to this
	// handler's event owner.
	starWake    chan struct{}
	starMu      sync.Mutex
	starApplies []starApply

	// backfillGate enforces a 30 s minimum between reconnect-driven
	// catch-up passes. Per-handler so each workspace has its own gate.
	// Initialized at construction with window = 30 * time.Second.
	backfillGate dedupeGate

	// counts, recheckDelay and recheck drive the client.counts re-read
	// after a delete (delete_unread.go). A nil counts disables it.
	counts       reconnectClient
	recheckDelay time.Duration
	recheck      unreadRecheck

	// refreshChannel reloads one channel from the server through the
	// same path a channel switch uses, and pushes the result into the
	// UI. The reconnect handler calls it for the channel on screen and
	// for nothing else — that is the whole of slk's post-reconnect
	// network work, alongside one client.counts.
	//
	// nil in tests that construct a handler for unrelated events.
	refreshChannel func(ctx context.Context, channelID string)

	// ensureThreadSubs kicks the workspace's throttled thread-
	// subscription sync (subscriptions.thread.getView). The reconnect
	// catch-up fires it on every pass — the threadSubsGate inside
	// owns the real throttling, so the kick itself is free.
	//
	// nil in tests that construct a handler for unrelated events.
	ensureThreadSubs func()

	// resolveConversation is conversations.info, for discoverConversation.
	// nil in tests that construct a handler for unrelated events.
	resolveConversation func(ctx context.Context, channelID string) (*slack.Channel, error)
	// lookupRetryAt holds when a refused or rate-limited discovery
	// lookup may run again. WebSocket goroutine only.
	lookupRetryAt map[string]time.Time

	// pendingRooms holds the `room` object of a message frame between
	// OnMessageRoom (called just before OnMessage by the dispatcher) and
	// the OnMessage that consumes it, keyed by channel/ts. WebSocket
	// goroutine only.
	pendingRooms map[string]json.RawMessage
}

// maxPendingRooms bounds pendingRooms against frames whose OnMessage never
// follows (a message_changed dropped as ephemeral, say).
const maxPendingRooms = 32

// OnMessageRoom implements slackclient.RoomObserver.
func (h *rtmEventHandler) OnMessageRoom(channelID, ts string, room json.RawMessage) {
	if h.pendingRooms == nil || len(h.pendingRooms) >= maxPendingRooms {
		h.pendingRooms = map[string]json.RawMessage{}
	}
	h.pendingRooms[channelID+"/"+ts] = room
}

// takeRoom returns and forgets the room OnMessageRoom stored for a message.
func (h *rtmEventHandler) takeRoom(channelID, ts string) json.RawMessage {
	k := channelID + "/" + ts
	room := h.pendingRooms[k]
	delete(h.pendingRooms, k)
	return room
}

var _ slackclient.RoomObserver = (*rtmEventHandler)(nil)

const discoveryRetryAfter = time.Minute

// discoverConversation adds a conversation the first time a message
// arrives on one slk does not know, and reports whether it did. The
// conversation-opened events are not enough: a group DM another user
// created mid-session delivered its messages here without ever getting
// a sidebar row. The message is the signal proven to arrive.
//
// A delivered message is treated as membership, so there is no
// is_member check (conversations.info has none for ims anyway).
func (h *rtmEventHandler) discoverConversation(channelID string) (sidebar.ChannelItem, core.ChannelFinderItem, bool) {
	if h.resolveConversation == nil {
		return sidebar.ChannelItem{}, core.ChannelFinderItem{}, false
	}
	if _, known := h.channelTypes[channelID]; known {
		return sidebar.ChannelItem{}, core.ChannelFinderItem{}, false
	}
	if time.Now().Before(h.lookupRetryAt[channelID]) {
		return sidebar.ChannelItem{}, core.ChannelFinderItem{}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ch, err := h.resolveConversation(ctx, channelID)
	if err != nil {
		log.Printf("workspace %s: looking up the conversation of an incoming message: %v", h.workspaceID, err)
		// A refusal or a rate limit will not clear by the next message,
		// and retrying each one would cost a blocking request per message
		// on a busy channel. A network error or timeout may clear, and a
		// quick burst of messages can be the only retry it gets.
		var rateLimited *slack.RateLimitedError
		var refused slack.SlackErrorResponse
		var wait time.Duration
		switch {
		case errors.As(err, &rateLimited):
			wait = rateLimited.RetryAfter
		case errors.As(err, &refused):
			wait = discoveryRetryAfter
		}
		if wait > 0 {
			if h.lookupRetryAt == nil {
				h.lookupRetryAt = map[string]time.Time{}
			}
			h.lookupRetryAt[channelID] = time.Now().Add(wait)
		}
		return sidebar.ChannelItem{}, core.ChannelFinderItem{}, false
	}
	delete(h.lookupRetryAt, channelID)
	debuglog.WS("discovered conversation from message: team=%s channel=%s mpim=%v im=%v", h.workspaceID, ch.ID, ch.IsMpIM, ch.IsIM)
	return h.addConversation(*ch)
}

// discoverAndPublish runs the message-start discovery block for
// channelID: learn a conversation this session has never seen - a
// group DM another user created mid-session arrives only as messages,
// never as a conversation-opened event - and publish it to the sidebar
// and finder when it is new. OnMessage runs the same two steps inline
// (discovery early, the publish late, after the read-state write); the
// grid event gate calls this for a message frame it dropped, so the
// session that lost the delivery race still learns the conversation.
// The gate runs on the same serialized event-owner goroutine as every
// other handler callback, and the shared unread state the publish
// wants was already written by whichever session won the race.
func (h *rtmEventHandler) discoverAndPublish(channelID string) {
	discovered, discoveredFinder, isNew := h.discoverConversation(channelID)
	if isNew {
		h.publishConversation(discovered, discoveredFinder)
	}
}

func (h *rtmEventHandler) OnMessage(channelID, userID, ts, text, threadTS, subtype string, changed, edited bool, files []slack.File, blocks slack.Blocks, attachments []slack.Attachment, botID, username string) {
	// Bot messages (bot_message) carry no user, only a bot_id + username.
	// Key the row on core.BotAuthorID and resolve its avatar/name via bots.info,
	// mirroring the fetch path's messageAuthor (cmd/slk/users.go).
	authorID := h.messageAuthor(userID, botID, username)
	if h.wsCtx != nil {
		h.wsCtx.Subteams.Request(subteamIDsInMessage(text, blocks, attachments))
	}
	room := h.takeRoom(channelID, ts)
	// Synchronous, so the channel's row and type exist before the writes
	// below. The UI hears of it only after the unread write.
	discovered, discoveredFinder, isNew := h.discoverConversation(channelID)
	hidden := h.suppressed != nil && h.suppressed(channelID, authorID)
	// Cache every message to SQLite, regardless of active workspace.
	// Guard against nil db so handlers constructed in tests (without
	// real persistence) don't panic.
	if h.db != nil {
		// A change echo carries only content; caching it whole would
		// reset the reply count and subtype (see cacheChange). Nor is
		// it a new arrival, so it leaves the sync state alone: a
		// change of an old message in a channel reconnect marked
		// stale would make it look fresh, and the next open would
		// skip the fetch of what was missed.
		if changed {
			h.cacheChange(channelID, ts, text, threadTS, files, blocks, attachments, room)
		} else {
			synthetic := slack.Message{Msg: slack.Msg{
				Type:            "message",
				Timestamp:       ts,
				User:            authorID,
				Text:            text,
				ThreadTimestamp: threadTS,
				SubType:         subtype,
				Files:           files,
				Blocks:          blocks,
				Attachments:     attachments,
				BotID:           botID,
			}}
			rawBytes, _ := json.Marshal(synthetic)
			rawBytes = slackclient.MergeRoom(rawBytes, room)
			h.db.UpsertMessage(cache.Message{
				TS:          ts,
				ChannelID:   channelID,
				WorkspaceID: h.workspaceID,
				UserID:      authorID,
				Text:        text,
				ThreadTS:    threadTS,
				Subtype:     subtype,
				RawJSON:     string(rawBytes),
				CreatedAt:   time.Now().Unix(),
			})
			if err := h.db.SetChannelSyncedAt(channelID, time.Now().Unix()); err != nil {
				debuglog.Cache("OnMessage: SetChannelSyncedAt %s: %v", channelID, err)
			}
			// Advance the per-channel ts watermark used by reconnect
			// backfill. Slack delivers WS messages in order, so receipt
			// of a message with ts=X implies we have no missing messages
			// with ts <= X on this channel: that is exactly the
			// invariant latest_synced_ts encodes. AdvanceChannelLatestSyncedTS
			// is no-regress, so out-of-order replay (e.g., a delayed
			// duplicate after reconnect) won't move the cursor backward.
			if _, err := h.db.AdvanceChannelLatestSyncedTS(channelID, ts); err != nil {
				debuglog.Cache("OnMessage: AdvanceChannelLatestSyncedTS %s ts=%s: %v", channelID, ts, err)
			}
		}
	}

	isThreadReply := threadTS != "" && threadTS != ts

	// Check if this message should trigger a desktop notification.
	// Do this before the active workspace check so inactive workspaces
	// can still trigger notifications. A change echo (an edit, an unfurl
	// arriving, a preview removed) re-delivers a message that already
	// had its chance to notify, so it never does. A join/leave notice is
	// never notification-worthy either -- Slack doesn't notify on them,
	// and an invitation join's text mentions the inviter, which would
	// otherwise false-positive OnMention for whoever did the inviting.
	//
	// Not unit-tested here: *notify.Notifier is a concrete type whose only
	// effect is an OS notification or a shell command, and OnMessage needs a
	// full handler (db, caches, program), so faking the gate is
	// disproportionate. The subtype list itself is pinned by the notice
	// tests in messages and slackclient.
	//
	// A suppressed author's message never notifies, mention or not.
	if !changed && !hidden && h.notifier != nil && h.notifyCfg.Enabled && !core.IsSystemNoticeSubtype(subtype) {
		isActiveWS := h.isActive != nil && h.isActive()
		activeChID := ""
		if h.activeChannelID != nil {
			activeChID = h.activeChannelID()
		}

		inSubscribedThread := false

		if h.notifyCfg.OnThreadReply && isThreadReply && h.db != nil {
			subscribed, err := h.db.IsThreadSubscribed(h.workspaceID, channelID, threadTS)
			if err != nil {
				debuglog.Cache("OnMessage: IsThreadSubscribed %s/%s: %v", channelID, threadTS, err)
			}

			inSubscribedThread = subscribed
		}

		ctx := notify.NotifyContext{
			CurrentUserID:      h.currentUserID,
			ActiveChannelID:    activeChID,
			IsActiveWS:         isActiveWS,
			OnMention:          h.notifyCfg.OnMention,
			OnDM:               h.notifyCfg.OnDM,
			OnKeyword:          h.notifyCfg.OnKeyword,
			OnThreadReply:      h.notifyCfg.OnThreadReply,
			OnActiveChannel:    h.notifyCfg.OnActiveChannel,
			IsDND:              h.wsCtx != nil && h.wsCtx.DNDEnabled && (h.wsCtx.DNDEndTS.IsZero() || time.Now().Before(h.wsCtx.DNDEndTS)),
			IsMuted:            h.wsCtx != nil && h.wsCtx.MuteStore != nil && h.wsCtx.MuteStore.IsMuted(channelID),
			InSubscribedThread: inSubscribedThread,
		}
		chType := h.channelTypes[channelID]
		// Pass the raw userID (not authorID): ShouldNotify's self-message
		// suppression keys on the human sender, and a bot message
		// (userID == "", authorID == botID) can never be "you" — so the
		// empty userID is intentional, not a bug to "fix" later.
		if notify.ShouldNotify(ctx, channelID, userID, text, chType) {
			senderName := authorID
			if resolved, ok := h.userNames.Get(authorID); ok {
				senderName = resolved
			} else if username != "" {
				senderName = username
			}
			chName := h.channelNames[channelID]
			title := h.workspaceName + ": #" + chName
			if chType == "dm" || chType == "group_dm" {
				title = h.workspaceName + ": " + senderName
			}
			var groupNames map[string]string
			if h.wsCtx != nil {
				groupNames = h.wsCtx.UserGroups()
			}
			// Just the mentioned names, not a copy of the whole store:
			// the stripper wants a plain map.
			body := senderName + ": " + notify.StripSlackMarkupWithUserGroups(text, h.userNames.MentionedNames(text), groupNames)
			// One notification per message. On a grid an inactive
			// sibling's copy of the frame can reach this path first,
			// and the active socket's copy (never gated) reaches it
			// again; notifyOnce keeps the second one silent. Keyed by
			// (channel, ts), unique per message.
			if notifyOnce(channelID, ts) {
				go func() {
					if err := h.notifier.Notify(title, body); err != nil {
						debuglog.Notify("notification failed: %v", err)
					}
				}()
			}
		}
	}

	// Read-state: mark the channel has_unread=true for every eligible
	// message. Mirrors Slack's channel-unread semantics — non-broadcast
	// thread replies do not mark the parent channel unread (only
	// top-level messages and thread_broadcast subtypes do), and neither
	// your own sends nor edits of existing messages do (see the two
	// exclusions below).
	//
	// There is deliberately NO active-channel exemption here. Whether
	// the user can actually see the active channel depends on terminal
	// focus, which is only known on the UI goroutine. reduceNewMessage
	// owns that decision and clears this flag by marking read when the
	// terminal is focused; if the mark fails, or the terminal is
	// blurred, the flag correctly stands.
	//
	// This write runs for BOTH active and inactive workspaces; the
	// active/inactive split below only governs the UI dispatch path,
	// not durable read state.
	isBroadcast := subtype == "thread_broadcast"
	channelEligible := !isThreadReply || isBroadcast
	// Self-sends and change echoes are excluded because reduceNewMessage
	// returns BEFORE its read-state tail for both (reducer_send.go, the
	// Changed and IsSelfSent arms). Nothing on the UI side would ever
	// clear a flag set here, so it would stick until the next channel
	// entry — the dot would appear on the channel you just posted in.
	//
	// Your own message never makes a channel unread on Slack, whichever
	// client sent it, so the exclusion is global rather than scoped to
	// the active channel.
	//
	// The userID != "" guard is defensive, not load-bearing. A bot
	// message carries userID == "", so a bare equality would treat
	// every one of them as self-authored — and silently stop flagging
	// their channels — the moment h.currentUserID were empty. That
	// cannot happen today: currentUserID is assigned once in the
	// handler's struct literal (main.go:2076) from wctx.UserID and is
	// never reassigned, so no message can reach this handler before it
	// is populated. The adjacent notification path ships the unguarded
	// form (internal/notify/notifier.go:68) without incident, which
	// corroborates that. The guard is kept anyway because the failure
	// it prevents is silent, it costs one comparison, and it matches
	// App.isOwnMessage (internal/ui/app.go:3082).
	//
	// Keyed on the raw userID for the same reason the notification
	// block above is: "did I write this" is a question about the human
	// sender. authorID would behave identically today, since it only
	// diverges for bot messages and a B-prefixed bot ID cannot equal a
	// U-prefixed user ID — the choice is about intent, not a
	// behavioral difference.
	isSelfMessage := userID != "" && userID == h.currentUserID
	// changed is true only for message_changed (dispatchWebSocketEvent):
	// a re-delivery of a message the channel already accounted for.
	// Editing it, or an unfurl landing on it, does not make the channel
	// unread on Slack. It is not `edited`: an unfurl is a change nobody
	// edited, and would otherwise mark the channel unread again.
	//
	// A join/leave notice doesn't make the channel unread on Slack
	// either -- excluded here so the mention-badge check below (nested
	// in this same gate) inherits it for free, same as isSelfMessage.
	//
	// Nor does a suppressed author's message: the user asked not to
	// see it, so it must not draw them to the channel either.
	shouldMarkChannel := channelEligible && !isSelfMessage && !changed && !hidden && !core.IsSystemNoticeSubtype(subtype)
	if h.db != nil && shouldMarkChannel {
		h.recheck.superseded(channelID)
		if err := h.db.UpdateChannelReadState(channelID, "", true); err != nil {
			log.Printf("Warning: failed to set has_unread for %s: %v", channelID, err)
		}
		// Mention badge: bump the count when this message mentions the
		// user. Deliberately nested inside the has_unread write's own
		// gate rather than repeating its conditions, so the dot and the
		// badge can never disagree about whether a message "arrived
		// unread". Everything shouldMarkChannel excludes -- thread
		// replies that are not broadcasts, self-authored messages, and
		// changes -- is excluded from the badge for free.
		//
		// That an edit cannot badge is inherited, not incidental: a
		// message_changed re-delivery does not make a channel unread on
		// Slack, so a mention added by editing an existing message
		// surfaces at the next client.counts refresh rather than
		// immediately. Consistency with the dot is worth more than
		// immediacy here.
		//
		// Conversation type decides what counts. Slack reports every
		// unread message in mention_count for ims and mpims, and only
		// @-mentions for channels; matching that split here keeps local
		// increments consistent with the server value that will later
		// overwrite them. That split is unverified against a live
		// capture — see UnreadInfo's doc in internal/slack/client.go.
		//
		// "app" belongs in the DM branch because it is not one of
		// Slack's conversation kinds: buildChannelItem invents it for an
		// is_im conversation whose peer is a bot, purely so the sidebar
		// can group Apps separately. Slack reports human DMs and app DMs
		// alike in the `ims` block, so omitting "app" here would badge
		// an app DM from the server at boot and then never increment it
		// live. See "Conversation types: Slack's three kinds vs slk's
		// five" in docs/superpowers/specs/2026-09-09-mention-badges-design.md.
		//
		// No self-author check here: isSelfMessage above already
		// excludes it from shouldMarkChannel, so a duplicate test would
		// be dead code that a future reader could "fix" in one place and
		// not the other. A bot message still reaches this line, since
		// isSelfMessage's userID != "" guard lets it through, and
		// mention.InText's empty-self guard makes the direct-mention
		// probe a no-op for it while still honouring @here/@channel.
		if messageMentionsSelf(h.channelTypes[channelID], text, h.currentUserID) {
			// Once per message: a grid sibling's copy of the frame can
			// reach this write first, and the active socket's copy
			// (never gated) reaches it again - without the guard one
			// @-mention badges as 2 until the next counts refresh.
			if mentionBumpedOnce(channelID, ts) {
				if err := h.db.IncrementChannelMentionCount(channelID); err != nil {
					log.Printf("Warning: failed to increment mention count for %s: %v", channelID, err)
				}
			}
		}
	}

	if isNew {
		// The sidebar's staleness filter reads read state when the row
		// arrives, and hides a never-opened DM that is not yet unread.
		h.publishConversation(discovered, discoveredFinder)
	}

	if h.isActive != nil && !h.isActive() {
		// Inactive workspace — durable read state is already settled
		// above (written, or deliberately skipped). Fire a
		// ReadStateChangedMsg so the workspace rail refreshes its dot
		// through railUnreadWorkspaces. The sidebar's Invalidate is
		// a no-op here because the active workspace's sidebar isn't
		// showing this channel anyway.
		switch {
		case shouldMarkChannel:
			debuglog.Cache("OnMessage: team=%s channel=%s ts=%s subtype=%q thread_ts=%s decision=inactive_workspace_persisted",
				h.workspaceID, channelID, ts, subtype, threadTS)
		case !channelEligible:
			debuglog.Cache("OnMessage: team=%s channel=%s ts=%s subtype=%q thread_ts=%s decision=skipped_thread_reply_inactive",
				h.workspaceID, channelID, ts, subtype, threadTS)
		default:
			debuglog.Cache("OnMessage: team=%s channel=%s ts=%s subtype=%q thread_ts=%s decision=skipped_self_or_change_inactive",
				h.workspaceID, channelID, ts, subtype, threadTS)
		}
		// One message, not one per grid sibling: the receiver ignores
		// WorkspaceID and refreshes every rail dot each time, so a
		// per-sibling fan-out from whichever session survived the
		// dedupe would just repeat the same refresh N times.
		if h.program != nil {
			h.program.Send(ui.ReadStateChangedMsg{
				WorkspaceID: h.workspaceID,
				ChannelID:   channelID,
			})
		}
		return
	}

	item := h.messageItemFromEvent(authorID, userID, username, ts, text, threadTS, subtype, edited, files, blocks, attachments)
	item.BotID = botID
	var request func(string)
	if h.wsCtx != nil && h.wsCtx.UserResolver != nil {
		request = h.wsCtx.UserResolver.Request
	}
	item.HuddleRoom = resolveHuddleUsers(core.ParseHuddleRoom(room), h.userNames, h.db, request)
	debuglog.Cache("OnMessage: team=%s channel=%s ts=%s subtype=%q thread_ts=%s decision=dispatched_to_app",
		h.workspaceID, channelID, ts, subtype, threadTS)
	if h.program != nil {
		h.program.Send(ui.NewMessageMsg{ChannelID: channelID, Message: item, Changed: changed})
		// Off a grid the active arm sends no ReadStateChangedMsg of
		// its own (the NewMessageMsg path owns the visible update), but
		// on a grid this may be the only handler whose copy of the
		// frame survived the dedupe, so the rail dots refresh from
		// here - once, for the same reason as the inactive arm above.
		if onGrid := h.gridSiblings != nil && len(h.gridSiblings()) > 1; onGrid {
			h.program.Send(ui.ReadStateChangedMsg{
				WorkspaceID: h.workspaceID,
				ChannelID:   channelID,
			})
		}
	}
}

// cacheChange writes a message_changed echo (an edit, an unfurl
// landing, a preview removed) to the cache. What reaches OnMessage of
// it is partial: no reply count, and the dispatcher passes no subtype. So it
// changes only the content of the cached row (ApplyMessageChange) and
// keeps the reply count of a thread parent and the subtype of a
// broadcast, which a reload from cache reads back. The echo's thread_ts
// only fills a row that has none.
//
// A change for a message the cache does not hold is not written: the
// next fetch that reaches it caches the whole message.
func (h *rtmEventHandler) cacheChange(channelID, ts, text, threadTS string, files []slack.File, blocks slack.Blocks, attachments []slack.Attachment, room json.RawMessage) {
	change := cache.MessageChange{Text: text, ThreadTS: threadTS, Room: room}
	if len(files) > 0 {
		change.Files, _ = json.Marshal(files)
	}
	if len(blocks.BlockSet) > 0 {
		change.Blocks, _ = json.Marshal(blocks)
	}
	if len(attachments) > 0 {
		change.Attachments, _ = json.Marshal(attachments)
	}
	found, err := h.db.ApplyMessageChange(channelID, ts, change)
	switch {
	case err != nil:
		debuglog.Cache("OnMessage: team=%s channel=%s ts=%s change not cached: %v", h.workspaceID, channelID, ts, err)
	case !found:
		debuglog.Cache("OnMessage: team=%s channel=%s ts=%s change for no live cached row, not cached", h.workspaceID, channelID, ts)
	}
}

// messageAuthor returns the ID a WebSocket message is attributed to. A
// bot message carries no user, only a bot_id and username: it is keyed
// on core.BotAuthorID and its avatar/name resolved via bots.info, mirroring
// the fetch-path messageAuthor helper.
func (h *rtmEventHandler) messageAuthor(userID, botID, username string) string {
	if userID != "" || botID == "" {
		return userID
	}
	if h.wsCtx != nil && h.wsCtx.UserResolver != nil {
		h.wsCtx.UserResolver.RequestBot(botID, username)
	}
	return core.BotAuthorID(botID, username)
}

// messageItemFromEvent builds the UI's MessageItem for a message that
// arrived over the WebSocket: resolves the author's display name
// (requesting it when unknown; a bot's username stands in until
// bots.info answers) and converts files, blocks and legacy attachments.
// Shared by OnMessage and OnEphemeralMessage.
func (h *rtmEventHandler) messageItemFromEvent(authorID, userID, username, ts, text, threadTS, subtype string, edited bool, files []slack.File, blocks slack.Blocks, attachments []slack.Attachment) messages.MessageItem {
	userName, ok := resolveUserCached(authorID, h.userNames, h.db)
	if !ok {
		userName = authorID
		if userID != "" {
			if h.wsCtx != nil && h.wsCtx.UserResolver != nil {
				h.wsCtx.UserResolver.Request(userID)
			}
		} else if username != "" {
			userName = username
		}
	} else if userID != "" && h.wsCtx != nil && h.wsCtx.UserResolver != nil {
		h.wsCtx.UserResolver.CheckFresh(userID)
	}
	item := messages.MessageItem{
		TS:                ts,
		UserID:            authorID,
		UserName:          userName,
		Text:              text,
		Timestamp:         formatTimestamp(ts, h.tsFormat),
		ThreadTS:          threadTS,
		Subtype:           subtype,
		IsEdited:          edited,
		Attachments:       extractAttachments(files),
		Blocks:            extractBlocks(blocks),
		LegacyAttachments: extractLegacyAttachments(attachments),
	}
	var resolver *userResolver
	var channels *channelResolver
	if h.wsCtx != nil {
		resolver = h.wsCtx.UserResolver
		channels = h.wsCtx.ChannelResolver
	}
	resolveMessageMentions(item, h.userNames, h.db, resolver, channels)
	return item
}

// OnEphemeralMessage handles a message only the current user can see:
// Slackbot's "not in this channel" notice, an app's slash-command
// reply. Slack never returns these from history, so nothing durable is
// touched -- no cache row, no sync watermark, no unread or mention
// write, no conversation discovery, no notification. It goes to the UI
// only, and only for the active workspace: there is nowhere to keep one
// for later.
func (h *rtmEventHandler) OnEphemeralMessage(m slackclient.EphemeralMessage) {
	if h.isActive != nil && !h.isActive() {
		debuglog.Cache("OnEphemeralMessage: team=%s channel=%s ts=%s decision=dropped_inactive_workspace",
			h.workspaceID, m.ChannelID, m.TS)
		return
	}
	authorID := h.messageAuthor(m.UserID, m.BotID, m.Username)
	item := h.messageItemFromEvent(authorID, m.UserID, m.Username, m.TS, m.Text, m.ThreadTS, m.Subtype, false, nil, m.Blocks, m.Attachments)
	applyActionIDs(item.LegacyAttachments, m.ActionIDs)
	item.Ephemeral = true
	item.BotID = m.BotID
	debuglog.Cache("OnEphemeralMessage: team=%s channel=%s ts=%s thread_ts=%s decision=dispatched_to_app",
		h.workspaceID, m.ChannelID, m.TS, m.ThreadTS)
	if h.program != nil {
		h.program.Send(ui.NewMessageMsg{ChannelID: m.ChannelID, Message: item})
	}
}

// OnViewOpened shows a modal an app opened for the user. Slack sends
// the whole view, so no fetch is needed; a frame that names only the
// view opens an empty dialog the user can still close.
func (h *rtmEventHandler) OnViewOpened(v slackclient.View) {
	if h.isActive != nil && !h.isActive() {
		return
	}
	if h.program == nil {
		return
	}
	h.program.Send(ui.AppViewOpenedMsg{TeamID: h.workspaceID, View: convertAppView(&v)})
}

// OnViewUpdated refreshes an open modal. Slack may omit the view and
// leave fetching it to the client.
func (h *rtmEventHandler) OnViewUpdated(viewID string, v *slackclient.View) {
	if h.isActive != nil && !h.isActive() {
		return
	}
	if h.program == nil {
		return
	}
	if v != nil {
		h.program.Send(ui.AppViewUpdatedMsg{TeamID: h.workspaceID, View: convertAppView(v)})
		return
	}
	if viewID == "" {
		// views.get needs an ID; a frame naming neither a view nor an
		// ID cannot refresh anything, and fetching "" would only toast
		// an error.
		debuglog.WS("view_updated: no view and no view_id; ignoring")
		return
	}
	h.program.Send(ui.AppViewNeedsRefreshMsg{TeamID: h.workspaceID, ViewID: viewID})
}

func (h *rtmEventHandler) OnMessageDeleted(channelID, ts string) {
	if err := h.db.DeleteMessage(channelID, ts); err != nil {
		log.Printf("Warning: failed to soft-delete cached message %s/%s: %v", channelID, ts, err)
	}
	h.recheckUnread(channelID)
	if h.isActive != nil && !h.isActive() {
		// Inactive workspace — nothing to update in the UI.
		return
	}
	h.program.Send(ui.WSMessageDeletedMsg{ChannelID: channelID, TS: ts})
}

func (h *rtmEventHandler) OnReactionAdded(channelID, ts, userID, emojiName string) {
	// Update cache regardless of active state. The append is
	// idempotent: on a grid, an inactive sibling's copy of the frame
	// can run this handler before the active socket's copy (never
	// gated) runs it again, and appending twice would double the
	// count. The UI dispatch below still runs for the active handler
	// either way.
	rows, err := h.db.GetReactions(ts, channelID)
	if err == nil {
		found := false
		for _, r := range rows {
			if r.Emoji == emojiName {
				for _, uid := range r.UserIDs {
					if uid == userID {
						found = true
						break
					}
				}
				if !found {
					userIDs := append(r.UserIDs, userID)
					_ = h.db.UpsertReaction(ts, channelID, emojiName, userIDs, r.Count+1)
				}
				found = true
				break
			}
		}
		if !found {
			_ = h.db.UpsertReaction(ts, channelID, emojiName, []string{userID}, 1)
		}
	}

	if h.isActive != nil && !h.isActive() {
		return
	}

	h.program.Send(ui.ReactionAddedMsg{
		ChannelID: channelID,
		MessageTS: ts,
		UserID:    userID,
		Emoji:     emojiName,
	})
}

func (h *rtmEventHandler) OnReactionRemoved(channelID, ts, userID, emojiName string) {
	// Update cache regardless of active state
	rows, err := h.db.GetReactions(ts, channelID)
	if err == nil {
		for _, r := range rows {
			if r.Emoji == emojiName {
				var newUserIDs []string
				present := false
				for _, uid := range r.UserIDs {
					if uid != userID {
						newUserIDs = append(newUserIDs, uid)
					} else {
						present = true
					}
				}
				// Only write when the user was actually present: a
				// grid sibling's copy of the frame may have already
				// removed them, and decrementing again would double
				// the removal. One exception: Slack truncates UserIDs
				// on busy reactions, so an unlisted user may still
				// hold the reaction - when the list is shorter than
				// the count, decrement anyway, off a grid (a grid
				// sibling cannot be told from a truncated list, so
				// there the conservative skip stands and the count
				// self-heals at the next history fetch).
				if !present {
					// The grid test is the RESULT, not the field:
					// main.go wires a gridSiblings closure onto every
					// handler, so the field is never nil in
					// production - off a grid it returns nil (the
					// same shape railRefreshTargets tests).
					onGrid := h.gridSiblings != nil && len(h.gridSiblings()) > 0
					if r.Count > len(r.UserIDs) && !onGrid {
						_ = h.db.UpsertReaction(ts, channelID, emojiName, newUserIDs, r.Count-1)
					}
					break
				}
				if len(newUserIDs) == 0 {
					_ = h.db.DeleteReaction(ts, channelID, emojiName)
				} else {
					_ = h.db.UpsertReaction(ts, channelID, emojiName, newUserIDs, r.Count-1)
				}
				break
			}
		}
	}

	if h.isActive != nil && !h.isActive() {
		return
	}

	h.program.Send(ui.ReactionRemovedMsg{
		ChannelID: channelID,
		MessageTS: ts,
		UserID:    userID,
		Emoji:     emojiName,
	})
}

func (h *rtmEventHandler) OnUserTyping(channelID, userID string) {
	if h.program == nil {
		return
	}
	h.program.Send(ui.UserTypingMsg{
		ChannelID:   channelID,
		UserID:      userID,
		WorkspaceID: h.workspaceID,
	})
}

func (h *rtmEventHandler) OnAssistantStatus(s slackclient.AssistantStatus) {
	// The status names the app; one slk has not seen yet is fetched,
	// as an unknown message author is, so it does not stay a raw ID.
	if s.Status != "" {
		if _, ok := resolveUserCached(s.BotUserID, h.userNames, h.db); !ok && h.wsCtx != nil && h.wsCtx.UserResolver != nil {
			h.wsCtx.UserResolver.Request(s.BotUserID)
		}
	}
	if h.program == nil {
		return
	}
	h.program.Send(ui.BotStatusMsg{
		WorkspaceID: h.workspaceID,
		ChannelID:   s.ChannelID,
		ThreadTS:    s.ThreadTS,
		BotUserID:   s.BotUserID,
		Status:      s.Status,
	})
}
