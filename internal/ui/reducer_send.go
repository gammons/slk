// internal/ui/reducer_send.go
//
// Message-lifecycle reducer for App.Update (Phase 4i).
//
// Owns the eleven Update arms that cover the inbound and outbound
// message lifecycle for channel messages (thread-reply lifecycle
// lives in reducer_threads.go):
//
//	NewMessageMsg            - inbound WS event for any channel:
//	                           change-echo update, self-send dedup
//	                           (recorded + early-arrival in-flight
//	                           guards), append-to-pane, staging a
//	                           focus-gated read-cursor advance or
//	                           surfacing the unread dot, and
//	                           threads-list dirty-bump for replies.
//	SendMessageMsg           - user send: optimistic placeholder +
//	                           chat.postMessage call.
//	MessageSentMsg           - send landed: swap placeholder for
//	                           authoritative message, and move a
//	                           thread opened on it to the real ts.
//	MessageSendFailedMsg     - send failed: roll back placeholder,
//	                           close a thread opened on it, and
//	                           fire SendFailed toast.
//	EditMessageMsg           - user edit: chat.update call.
//	MessageEditedMsg         - edit result: leave edit mode + on
//	                           failure fire EditFailed toast.
//	DeleteMessageMsg         - user delete: chat.delete call.
//	MessageDeletedMsg        - delete result: on failure fire
//	                           DeleteFailed toast.
//	MarkUnreadMsg            - user mark-unread: subscriptions
//	                           mark call.
//	MessageMarkedUnreadMsg   - mark-unread result: apply local
//	                           read-state mark + fire success or
//	                           failure toast.
//	WSMessageDeletedMsg      - inbound WS delete echo: remove from
//	                           both panes, cancel any in-flight
//	                           edit of this message, close the
//	                           thread panel if the deleted message
//	                           is the open thread's parent.
//
// Free reducer (not controller-absorbed): these arms cooperate on
// the messagepane, threadPanel, selfSend, editController, sidebar
// read-state, and the message service. No single existing
// controller owns all of that cross-section.
//
// Helpers (applyChannelMark, applyThreadMarkUnread, scheduleThreadsDirty,
// recordChannelMark, recordThreadMark, scheduleMarkFlush,
// notifyReadStateChanged, userNameFor, nowFormatted, cancelEdit,
// CloseThread) stay on App; the reducer calls them via `a`.
package ui

import (
	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/debuglog"
	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/slack/mrkdwn"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/messages/blockkit"
	"github.com/gammons/slk/internal/ui/statusbar"
)

var reduceSend reducerFunc = func(a *App, msg tea.Msg) (tea.Cmd, bool) {
	switch m := msg.(type) {
	case NewMessageMsg:
		return reduceNewMessage(a, m), true

	case SendMessageMsg:
		return reduceSendMessage(a, m), true

	case messageForwardedMsg:
		if m.teamID != a.activeTeamID {
			return nil, true
		}
		// A concurrent compose send can suppress the forward's self-authored
		// WS echo. Reconcile the HTTP result without touching drafts or
		// placeholders. AppendMessage deduplicates echoes that arrived first.
		a.noteForwardStandIn(m.message.TS)
		for _, mm := range a.modelsForChannel(m.channelID) {
			mm.AppendMessage(cloneMessageItem(m.message))
			// A forward is the user's own action: show it even if they
			// were scrolled up.
			mm.GoToBottom()
		}
		return func() tea.Msg { return ToastMsg{Text: "Message forwarded to " + m.destination} }, true

	case MessageSentMsg:
		// The chat.postMessage HTTP response landed. If a
		// "local:..." placeholder is in the pane from the
		// instant-display path (SendMessageMsg above), swap it for
		// the authoritative message. Otherwise -- e.g. test paths
		// firing MessageSentMsg directly, or the user navigated
		// away and back between Enter and the HTTP response --
		// fall back to UpsertSelfSent which appends-or-replaces
		// by Slack TS.
		//
		// UpsertSelfSent is also the fallback for any racing WS
		// echo that managed to slip past selfSendInFlight: if
		// AppendMessage stored the echo's normalised text first,
		// UpsertSelfSent replaces it with our converted-mrkdwn
		// text. See internal/ui/messages/model.go for both
		// methods' contracts.
		a.selfSend.EndSend(m.ChannelID)
		if m.Message.TS == "" {
			return nil, true
		}
		a.selfSend.RecordSent(m.Message.TS)
		for _, mm := range a.modelsForChannel(m.ChannelID) {
			// Per-model clone: fresh post responses carry no
			// reactions today, but a shared Reactions array across
			// sibling models would corrupt on the first in-place
			// UpdateReaction — clone is the cheap insurance.
			item := cloneMessageItem(m.Message)
			if !mm.SwapLocalSent(m.LocalTS, item) {
				mm.UpsertSelfSent(item)
			}
		}
		// A thread opened on the placeholder is keyed by its local ts,
		// which Slack refuses as a reply's thread_ts. Any reply in it
		// went out with that ts and fails, so none is kept.
		if a.threadVisible && a.threadPanel.ThreadTS() == m.LocalTS {
			a.threadPanel.SetThread(cloneMessageItem(m.Message), nil, m.ChannelID, m.Message.TS)
			a.threadCompose.RebindThread(m.Message.TS)
		}
		return nil, true

	case MessageSendFailedMsg:
		// The chat.postMessage HTTP call failed; roll back the
		// optimistic placeholder so the user can see the send
		// didn't go through. A toast surfaces the reason.
		a.selfSend.EndSend(m.ChannelID)
		if m.LocalTS != "" {
			for _, mm := range a.modelsForChannel(m.ChannelID) {
				mm.RemoveLocalSent(m.LocalTS)
			}
			// A thread opened on the placeholder now has no message,
			// as when a parent is deleted.
			if a.threadPanel.ThreadTS() == m.LocalTS {
				a.closeThreadOfGoneParent()
			}
		}
		if cmd := a.sendFailedCmd(m.ChannelID, m.Reason); cmd != nil {
			return cmd, true
		}
		reason := m.Reason
		return func() tea.Msg {
			return statusbar.SendFailedMsg{Reason: reason}
		}, true

	case EditMessageMsg:
		a.selfSend.MarkInFlight(m.ChannelID)
		messageSvc := a.messageSvc
		chID, ts, text := ids.ChannelID(m.ChannelID), ids.MessageTS(m.TS), m.NewText
		return func() tea.Msg {
			return messageSvc.Edit(chID, ts, text)
		}, true

	case MessageEditedMsg:
		// Only exit edit mode if this result matches the edit
		// that's currently in flight. A stale result from a
		// previously cancelled or replaced edit must not clobber
		// the current one.
		if a.editing.Matches(m.ChannelID, m.TS) {
			a.cancelEdit()
		}
		if m.Err == nil {
			return nil, true
		}
		reason := m.Err.Error()
		return func() tea.Msg {
			return statusbar.EditFailedMsg{Reason: reason}
		}, true

	case DeleteMessageMsg:
		messageSvc := a.messageSvc
		chID, ts := ids.ChannelID(m.ChannelID), ids.MessageTS(m.TS)
		return func() tea.Msg {
			return messageSvc.Delete(chID, ts)
		}, true

	case MarkUnreadMsg:
		messageSvc := a.messageSvc
		chID := ids.ChannelID(m.ChannelID)
		threadTS := ids.ThreadTS(m.ThreadTS)
		boundaryTS := ids.MessageTS(m.BoundaryTS)
		n := m.UnreadCount
		return func() tea.Msg {
			return messageSvc.MarkUnread(chID, threadTS, boundaryTS, n)
		}, true

	case MessageDeletedMsg:
		if m.Err == nil {
			return nil, true
		}
		reason := m.Err.Error()
		return func() tea.Msg {
			return statusbar.DeleteFailedMsg{Reason: reason}
		}, true

	case MessageMarkedUnreadMsg:
		if m.Err != nil {
			reason := m.Err.Error()
			return func() tea.Msg {
				return statusbar.MarkUnreadFailedMsg{Reason: reason}
			}, true
		}
		if m.ThreadTS == "" {
			a.applyChannelMark(m.ChannelID, m.BoundaryTS, m.UnreadCount)
		} else {
			a.applyThreadMarkUnread(m.ChannelID, m.ThreadTS, m.BoundaryTS)
		}
		return func() tea.Msg {
			return statusbar.MarkedUnreadMsg{}
		}, true

	case WSMessageDeletedMsg:
		debuglog.Cache("WSMessageDeletedMsg: channel=%s ts=%s active=%s",
			m.ChannelID, m.TS, a.activeChannelID)
		for _, mm := range a.modelsForChannel(m.ChannelID) {
			mm.RemoveMessageByTS(m.TS)
		}
		if m.ChannelID == a.threadPanel.ChannelID() {
			a.threadPanel.RemoveMessageByTS(m.TS)
		}
		// If the deleted message is the one currently being
		// edited, cancel the edit (the message is gone --
		// submitting would fail).
		if a.editing.Matches(m.ChannelID, m.TS) {
			a.cancelEdit()
		}
		// If the deleted message was the open thread's parent,
		// close the thread panel -- Slack deletes the entire
		// thread when the parent is deleted.
		if a.threadVisible && a.threadPanel.ThreadTS() == m.TS && m.ChannelID == a.threadPanel.ChannelID() {
			a.closeThreadOfGoneParent()
		}
		return a.dropActionPrompt(m.ChannelID, m.TS), true
	}
	return nil, false
}

// useKnownAuthorName gives a message that still shows its author's raw
// user ID the name the UI already holds. The resolver runs on another
// goroutine from the WebSocket handler and the fetchers: a name can land
// before the message built without it is reduced, and no later
// resolution will patch that row.
func (a *App) useKnownAuthorName(msg *messages.MessageItem) {
	if msg.UserID == "" || (msg.UserName != "" && msg.UserName != msg.UserID) {
		return
	}
	if name := a.userNames[msg.UserID]; name != "" {
		msg.UserName = name
	}
}

// useKnownAuthorNames is useKnownAuthorName for a loaded page, in place.
func (a *App) useKnownAuthorNames(msgs []messages.MessageItem) {
	for i := range msgs {
		a.useKnownAuthorName(&msgs[i])
	}
}

// reduceNewMessage handles NewMessageMsg. Extracted because the
// arm is ~100 lines covering six decision branches (change echo,
// self-send dedup, early-arrival in-flight guard, the ephemeral
// display-only return, the read-state decision for the channel and
// thread cursors, threads-list dirty bump). The ephemeral branch
// returns after the message is displayed, before any read-state work.
func reduceNewMessage(a *App, m NewMessageMsg) tea.Cmd {
	debuglog.Cache("NewMessageMsg: channel=%s ts=%s thread_ts=%s active=%s",
		m.ChannelID, m.Message.TS, m.Message.ThreadTS, a.activeChannelID)
	a.useKnownAuthorName(&m.Message)
	if m.Changed {
		debuglog.Cache("NewMessageMsg: channel=%s ts=%s decision=applied_change_echo",
			m.ChannelID, m.Message.TS)
		// Change echo (message_changed: an edit, an unfurl, a removed
		// preview): update the existing message in place rather than
		// appending. Fan out to every window viewing the channel;
		// gate on the thread panel's channel for the thread cache
		// -- avoids touching panes showing a different channel.
		// This branch must run BEFORE the isSelfSent dedup below,
		// since changes to messages we recently sent would otherwise
		// be silently dropped (the TS is still in selfSentTSes).
		// An echo that no longer shows the preview being removed ends
		// that removal.
		a.previewRemovalEchoed(m.ChannelID, m.Message)
		closed := a.closeChangedActionPrompt(m.ChannelID, m.Message)
		for _, mm := range a.modelsForChannel(m.ChannelID) {
			mm.UpdateMessageInPlace(m.Message)
			// An edit that carries no room keeps the one already held.
			if m.Message.HuddleRoom != nil {
				mm.SetHuddleRoom(m.Message.TS, cloneHuddleRoom(m.Message.HuddleRoom))
			}
		}
		if m.ChannelID == a.threadPanel.ChannelID() {
			a.threadPanel.UpdateMessageInPlace(m.Message)
			a.threadPanel.UpdateParentInPlace(m.Message)
			if m.Message.HuddleRoom != nil {
				a.threadPanel.SetHuddleRoom(m.Message.TS, cloneHuddleRoom(m.Message.HuddleRoom))
			}
		}
		return closed
	}
	// Skip the WS echo of our own optimistic add. The corresponding
	// MessageSentMsg / ThreadReplySentMsg already updated the UI
	// and scheduled side effects; redoing them here would
	// double-render.
	if a.selfSend.IsSelfSent(m.Message.TS) {
		debuglog.Cache("NewMessageMsg: channel=%s ts=%s decision=skipped_self_send",
			m.ChannelID, m.Message.TS)
		return nil
	}
	// Early-arrival suppression: if the WS echo for an
	// slk-originated send arrives BEFORE the chat.postMessage HTTP
	// response (and therefore before recordSelfSent could fire),
	// drop it for self-user messages. Otherwise the WS-echo
	// version -- which carries Slack's normalised text (paragraph
	// breaks flattened for rich_text_block messages) -- renders
	// briefly, then flicker-replaces with the optimistic version.
	// See markSelfSendInFlight / selfSendInFlight comments.
	//
	// Cross-session messages from this user (sent via the official
	// Slack client while slk is open) do NOT update
	// lastSelfSendByChannel, so they pass through this guard.
	// An ephemeral is never an echo of chat.postMessage, so it is exempt.
	// A forward's echo is never an echo of a compose send, so it is exempt
	// from the in-flight guard; it must reach the stand-in swap below.
	standIn := a.takeForwardStandIn(m.Message.TS)
	if !standIn && !m.Message.Ephemeral && m.Message.UserID != "" && m.Message.UserID == a.currentUserID && a.selfSend.InFlight(m.ChannelID) {
		debuglog.Cache("NewMessageMsg: channel=%s ts=%s decision=skipped_self_send_in_flight",
			m.ChannelID, m.Message.TS)
		return nil
	}
	isThreadReply := m.Message.ThreadTS != "" && m.Message.ThreadTS != m.Message.TS
	// An app's message ends its "working" status in this channel even
	// when the clearing ai_assistant_status never arrives.
	if m.Message.UserID != "" {
		if !m.Message.Ephemeral {
			threadTS := ""
			if isThreadReply {
				threadTS = m.Message.ThreadTS
			}
			a.typing.clearUser(m.ChannelID, threadTS, m.Message.UserID)
		}
		a.typing.ClearBot(m.ChannelID, m.Message.UserID)
	}
	// Model writes fan out to EVERY window viewing the channel,
	// focused or not (Phase 3): visible-but-unfocused windows show
	// realtime traffic too.
	for _, mm := range a.modelsForChannel(m.ChannelID) {
		// Always add to the pane if it's a top-level message (no
		// ThreadTS or is the parent) or a thread_broadcast reply;
		// update the parent's reply count when a thread reply
		// arrives. cloneMessageItem: fresh WS messages carry no
		// reactions today, but a shared Reactions array across
		// sibling models would corrupt on the first in-place
		// UpdateReaction — clone is the cheap insurance.
		isBroadcast := m.Message.Subtype == "thread_broadcast"
		if standIn {
			// The real shared message replaces the forward's local
			// stand-in (AppendMessage would keep the stand-in).
			mm.UpsertSelfSent(cloneMessageItem(m.Message))
		} else if !isThreadReply || isBroadcast {
			mm.AppendMessage(cloneMessageItem(m.Message))
		}
		if isThreadReply && !m.Message.Ephemeral {
			mm.IncrementReplyCount(m.Message.ThreadTS, m.Message.TS, m.Message.UserID)
		}
	}
	// Route thread replies to the open thread panel keyed on the
	// PANEL's identity (its channel + thread ts), not the active
	// channel. The panel can be showing a thread from a non-active
	// channel — opened from the Threads view, or from a permalink
	// pointing into another channel; neither path touches
	// activeChannelID — and live replies must still land.
	// (Previously this lived inside the active-channel branch below,
	// so those panels went stale until a reopen forced a refetch.)
	//
	// Shared with the thread read-cursor gate below, which must not
	// drift from this one: the message is staged for a read-cursor
	// advance exactly when it is rendered into the open panel AND that
	// panel is drawn this frame (threadReplySeen). Whether that
	// advance is actually issued is decided later, at flush time, by
	// terminal focus.
	inOpenThreadPanel := a.threadVisible &&
		m.ChannelID == a.threadPanel.ChannelID() &&
		m.Message.ThreadTS == a.threadPanel.ThreadTS()
	if inOpenThreadPanel {
		a.threadPanel.AddReply(m.Message)
	}
	// Full screen or the stacked layout can leave the channel or the
	// open thread off screen; an arrival there is unseen and stays
	// unread.
	channelDrawn, threadDrawn := a.contentPanesDrawn()
	threadReplySeen := inOpenThreadPanel && threadDrawn
	if m.Message.Ephemeral {
		// Only the current user can see it, and Slack does not know it
		// as a message in the conversation: no read cursor may land on
		// its ts (Slack never returns it, so the cursor would sit
		// behind a ghost), it changes no read state, and it does not
		// make the threads list dirty. Display only.
		debuglog.Cache("NewMessageMsg: channel=%s ts=%s decision=ephemeral_display_only",
			m.ChannelID, m.Message.TS)
		onScreen := inOpenThreadPanel ||
			(a.view == ViewChannels && m.ChannelID == a.activeChannelID && !isThreadReply)
		if onScreen && messages.HasButtonActions(m.Message) {
			return a.enqueueActionPrompt(actionPromptRef{
				channelID: m.ChannelID, ts: m.Message.TS, threadTS: m.Message.ThreadTS,
			})
		}
		return nil
	}
	isBroadcast := m.Message.Subtype == "thread_broadcast"

	// Thread-eligible: a reply the user has on screen in the open
	// thread panel. The visibility gate mirrors the channel rule --
	// "the panel is open on this thread", not "the thread pane holds
	// slk-internal focus". Terminal focus is NOT checked here; it
	// gates the flush (scheduleMarkFlush), so a blurred reply stays
	// staged until the FocusMsg catch-up.
	if isThreadReply && threadReplySeen {
		a.recordThreadMark(m.ChannelID, m.Message)
	}

	// Channel-eligible: top-level messages and thread_broadcasts. Plain
	// thread replies never advance the parent channel cursor on Slack.
	if !isThreadReply || isBroadcast {
		switch {
		case m.ChannelID != a.activeChannelID:
			// Not the channel on screen. The has_unread=true DB write
			// already happened in the WS handler; force the sidebar and
			// workspace rail to re-read it.
			debuglog.Cache("NewMessageMsg: channel=%s ts=%s decision=mark_unread",
				m.ChannelID, m.Message.TS)
			a.notifyReadStateChanged()
		case !channelDrawn:
			// Selected, but full screen or the stacked layout has
			// another pane on screen. Unseen: stage nothing, so no
			// later flush marks it read, and show the dot from the
			// has_unread the WS handler just wrote. It is cleared by the
			// next channel entry, or by a later arrival the user sees
			// (a channel mark covers everything before it).
			debuglog.Cache("NewMessageMsg: channel=%s ts=%s decision=active_hidden_stay_unread",
				m.ChannelID, m.Message.TS)
			a.notifyReadStateChanged()
		case !a.messagepane.IsAtBottom():
			// On screen, but the user is reading history above the
			// newest messages. Unseen: do not advance the read cursor.
			debuglog.Cache("NewMessageMsg: channel=%s ts=%s decision=active_scrolled_up_stay_unread",
				m.ChannelID, m.Message.TS)
			a.notifyReadStateChanged()
		case a.terminalFocused:
			// On screen AND the user can actually see it: stage a read-
			// cursor advance. No notifyReadStateChanged, so this event
			// triggers no sidebar repaint -- the has_unread=true the WS
			// handler just wrote is cleared by the flush before
			// anything normally repaints the dot. Inside a tmux
			// session that has not yet proven focus reporting no flush
			// is armed (see autoMarkArmed), so there has_unread
			// survives and the dot appears at the next repaint --
			// which is what this arm did before it marked anything.
			debuglog.Cache("NewMessageMsg: channel=%s ts=%s decision=active_focused_mark_read",
				m.ChannelID, m.Message.TS)
			a.recordChannelMark(m.ChannelID, m.Message.TS)
		default:
			// Selected, but slk is in a background terminal / inactive
			// tmux window or pane. The user has NOT seen this, so show
			// the dot from the has_unread the WS handler just wrote.
			// The advance is still staged, but scheduleMarkFlush arms
			// no tick while blurred, so it sits until the FocusMsg
			// catch-up in reducer_focus.go issues it.
			debuglog.Cache("NewMessageMsg: channel=%s ts=%s decision=active_blurred_stay_unread",
				m.ChannelID, m.Message.TS)
			a.recordChannelMark(m.ChannelID, m.Message.TS)
			a.notifyReadStateChanged()
		}
	} else if threadReplySeen && a.terminalFocused {
		// On screen and visible: the thread mark staged above clears
		// it before anything would repaint the dot, the same reason
		// the channel arm skips the notification.
		debuglog.Cache("NewMessageMsg: channel=%s ts=%s decision=thread_reply_on_screen_mark_read",
			m.ChannelID, m.Message.TS)
	} else {
		// The reply never touches the channel's has_unread, but the WS
		// handler cached it before sending this message, and the rail's
		// thread half (railThreadsUnread in cmd/slk) reads that cache:
		// a subscribed thread with a newer reply is unread. Re-read now,
		// as the channel arm does, rather than waiting for the threads
		// list refresh scheduled below -- that fetch is dropped if the
		// user switches workspaces inside its debounce window.
		debuglog.Cache("NewMessageMsg: channel=%s ts=%s decision=thread_reply_refresh_rail",
			m.ChannelID, m.Message.TS)
		a.notifyReadStateChanged()
	}

	var cmds []tea.Cmd
	if c := a.scheduleMarkFlush(); c != nil {
		cmds = append(cmds, c)
	}
	// A thread reply (regardless of channel) may have changed the
	// involved-threads list -- ask for a re-query. A burst of replies
	// sends one dirty message each; the receiving arm in reduceThreads
	// is what collapses them into a single fetch.
	if m.Message.ThreadTS != "" {
		if c := a.scheduleThreadsDirty(); c != nil {
			cmds = append(cmds, c)
		}
	}
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(cmds...)
}

// reduceSendMessage handles SendMessageMsg. Extracted to keep the
// reduceSend dispatch switch readable -- this arm does optimistic
// placeholder + async chat.postMessage + LocalTS attachment.
func reduceSendMessage(a *App, m SendMessageMsg) tea.Cmd {
	// Mark in-flight regardless of whether a sender is wired --
	// the user's send intent is what controls WS-echo suppression
	// for self-user messages on this channel. BeginSend keeps that
	// going until the answer lands, however long the send takes.
	a.selfSend.BeginSend(m.ChannelID)
	a.recordEmojiInText(m.Text)
	// Instant-display: append an optimistic placeholder for the
	// active channel immediately, before the chat.postMessage HTTP
	// round-trip. The placeholder carries a "local:<n>" TS so the
	// MessageSentMsg / MessageSendFailedMsg handler can find and
	// swap (or remove) it once the HTTP result lands.
	//
	// We only render the placeholder in windows viewing the send's
	// channel (the focused window plus any same-channel siblings —
	// they must show the optimistic message too). For background
	// sends (rare -- would require sending while in a different
	// view) no window matches and we skip the placeholder; the HTTP
	// response will fall back to UpsertSelfSent's append path.
	//
	// Convert the user-typed CommonMark to Slack mrkdwn before
	// rendering so the placeholder picks up bold / italic / code /
	// link styling immediately. Without this, "**bold**" would
	// render literally until the chat.postMessage HTTP response
	// landed and the swap dropped in Slack's converted form. The
	// converter is the same one used by client.SendMessage, so the
	// placeholder and the swapped message render identically for
	// the common case (no rich_text_block paragraph quirks).
	localTS := a.selfSend.NextLocalTS()

	optimisticText := m.Text
	block := mrkdwn.Convert(m.Text)
	if block != nil {
		optimisticText = blockkit.RichTextToMrkdwn(blockkit.RichTextBlock{Elements: block.Elements})
	}

	for _, mm := range a.modelsForChannel(m.ChannelID) {
		mm.AppendMessage(messages.MessageItem{
			TS:        localTS,
			UserID:    a.currentUserID,
			UserName:  a.userNameFor(a.currentUserID),
			Text:      optimisticText,
			Timestamp: a.nowFormatted(),
		})
		// Sending is the user's own action: show the placeholder even if
		// they were scrolled up.
		mm.GoToBottom()
	}
	messageSvc := a.messageSvc
	chID, text := ids.ChannelID(m.ChannelID), m.Text
	return func() tea.Msg {
		result := messageSvc.Send(chID, text)
		// Attach LocalTS so the receiving handler can swap or
		// remove the placeholder. Senders shouldn't need to know
		// about LocalTS themselves.
		switch r := result.(type) {
		case MessageSentMsg:
			r.LocalTS = localTS
			return r
		case MessageSendFailedMsg:
			r.LocalTS = localTS
			return r
		}
		return result
	}
}
