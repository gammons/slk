// internal/ui/reducer_threads.go
//
// Thread-family reducer for App.Update (Phase 4h).
//
// Owns the twelve Update arms that drive the thread panel, the
// threads-list view, and the thread-reply send path:
//
//	ThreadMarkedRemoteMsg       - apply an inbound thread_marked event
//	                              to the local read state, skipping the
//	                              panel landmark when it is the echo of
//	                              a mark slk itself issued.
//	ThreadMarkedLocalMsg        - outcome of an slk-initiated
//	                              subscriptions.thread.mark: apply the
//	                              accepted cursor to list state only,
//	                              leaving the open panel's landmark
//	                              where opening the thread put it, or
//	                              log and leave read state alone when
//	                              Slack rejected it. The
//	                              echo-suppression record is written at
//	                              each issue site before the mark goes
//	                              out, never here — see selfMarkDedup.
//	ThreadFollowSetMsg          - Slack answered a follow or unfollow:
//	                              toast it and, when accepted, refresh
//	                              the threads list, which holds only
//	                              followed threads.
//	threadFetchDebounceMsg      - debounced j/k stop: fire the actual
//	                              thread fetch (drops stale generations
//	                              and post-navigation ticks).
//	ThreadRepliesLoadedMsg      - replies fetch returned: refresh the
//	                              panel, mark the thread as read, and
//	                              refresh the sidebar badge.
//	ThreadsViewActivatedMsg     - user opened the threads-list view:
//	                              switch view + focus, kick a list
//	                              fetch, open the highlighted thread.
//	ThreadsListLoadedMsg        - threads-list fetch returned: push
//	                              summaries + refresh badge, re-open
//	                              the highlighted thread if visible.
//	ThreadsListDirtyMsg         - "the list might be stale" from any of
//	                              its uncoordinated senders: open a
//	                              coalescing window, or join the open
//	                              one.
//	threadsListFetchMsg         - that window closing: run the refresh
//	                              fetch the window's messages asked for.
//	SendThreadReplyMsg          - user sent a reply: optimistic
//	                              placeholder + chat.postMessage call.
//	ThreadReplySentMsg          - reply landed: swap placeholder for
//	                              authoritative message, bump parent
//	                              reply count, mark threads list dirty.
//	ThreadReplySendFailedMsg    - reply failed: roll back the
//	                              placeholder + fire SendFailed toast.
//
// Free reducer (not controller-absorbed): these arms cooperate on
// the thread panel, the threads-list view, the sidebar's threads
// badge, the active channel's messages pane, the self-send dedup,
// and the threads service. No single existing controller owns all
// of that cross-section, and creating one would be a rename rather
// than an extraction (see Phase 3's WorkspaceService skip rationale).
//
// The helpers (applyThreadMarkEcho, applyThreadMarkListState,
// scheduleThreadsDirty, openSelectedThreadCmd) stay on App; this
// reducer calls them via `a`.
package ui

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/debuglog"
	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/slack/mrkdwn"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/messages/blockkit"
	"github.com/gammons/slk/internal/ui/statusbar"
)

var reduceThreads reducerFunc = func(a *App, msg tea.Msg) (tea.Cmd, bool) {
	var linkNav *pendingLinkNav
	if m, ok := msg.(permalinkThreadResultMsg); ok {
		p := m.nav
		if a.pendingLinkNav != p {
			return nil, true
		}
		if string(p.TeamID) != a.activeTeamID || string(p.ChannelID) != a.activeChannelID ||
			!a.threadVisible || string(p.ChannelID) != a.threadPanel.ChannelID() || string(p.ThreadTS) != a.threadPanel.ThreadTS() {
			a.pendingLinkNav = nil
			return nil, true
		}
		p.loadsDone++
		if p.loadsDone == m.loads {
			// Count nil/failure results too, but allow cache to populate the
			// panel if a failed fetch happened to arrive first.
			defer func() { a.pendingLinkNav = nil }()
		}
		if !m.authoritative && p.fetchApplied {
			return nil, true // late cache must not replace authoritative data
		}
		if replies, ok := m.result.(ThreadRepliesLoadedMsg); ok && m.authoritative && replies.Replies != nil {
			p.fetchApplied = true
		}
		linkNav = p
		msg = m.result
		if msg == nil {
			return nil, true
		}
	}
	switch m := msg.(type) {
	case ThreadMarkedRemoteMsg:
		// Via the echo helper: this event is also how slk's own thread
		// marks come back. See applyThreadMarkEcho.
		a.applyThreadMarkEcho(m.ChannelID, m.ThreadTS, m.LastRead)
		return nil, true

	case ThreadMarkedLocalMsg:
		if m.Err != nil {
			debuglog.Cache("ThreadMarkedLocalMsg: channel=%s thread_ts=%s failed: %v",
				m.ChannelID, m.ThreadTS, m.Err)
			return nil, true
		}
		// No self-mark recording here: both issue sites record before
		// handing off the cmd, so by the time this arrives the record
		// already exists and recording again would double-count and
		// suppress a second, foreign echo. See selfMarkDedup.
		//
		// List state only: this is slk's own mark completing, so the
		// open panel's landmark stays where opening the thread put it.
		// See applyThreadMarkListState.
		a.applyThreadMarkListState(m.ChannelID, m.ThreadTS, m.TS)
		return nil, true

	case ThreadFollowSetMsg:
		var refresh tea.Cmd
		if m.Err == nil {
			team := m.TeamID
			refresh = func() tea.Msg { return ThreadsListDirtyMsg{TeamID: team} }
		}
		k := threadKey{ids.TeamID(m.TeamID), m.ChannelID, m.ThreadTS}
		if want, ok := a.threadFollows[k]; ok && want != m.Follow {
			// The user changed their mind while this was in flight.
			return tea.Batch(a.sendThreadFollow(k, want), refresh), true
		}
		delete(a.threadFollows, k)
		if m.Err != nil {
			verb := "unfollow"
			if m.Follow {
				verb = "follow"
			}
			return toastWithClear(a, "Couldn't "+verb+" thread: "+m.Err.Error(), 5*time.Second), true
		}
		text := "Unfollowed thread"
		if m.Follow {
			text = "Following thread"
		}
		return tea.Batch(toastWithClear(a, text, 2*time.Second), refresh), true

	case threadFetchDebounceMsg:
		// Drop stale debounce ticks: a later j/k has scheduled a
		// fresh fetch and bumped the generation past this one.
		if m.gen != a.pendingThreadFetchGen {
			return nil, true
		}
		// Also drop if the user has navigated away (e.g. switched
		// to a different thread or closed the threads view) since
		// scheduling.
		if m.channelID != a.lastOpenedChannelID || m.threadTS != a.lastOpenedThreadTS {
			return nil, true
		}
		threads := a.threads
		chID := ids.ChannelID(m.channelID)
		threadTS := ids.ThreadTS(m.threadTS)
		var batch []tea.Cmd
		if cmd := cachedThreadRepliesCmd(threads, chID, threadTS); cmd != nil {
			batch = append(batch, cmd)
		}
		batch = append(batch, func() tea.Msg { return threads.Fetch(chID, threadTS) })
		return tea.Batch(batch...), true

	case ThreadRepliesLoadedMsg:
		if !(a.threadVisible && m.ThreadTS == a.threadPanel.ThreadTS()) {
			return nil, true
		}
		channelID := a.threadPanel.ChannelID()
		// nil Replies signals network failure (the fetcher logs the
		// error and returns nil); empty []MessageItem{} signals
		// "no replies yet". Skip the panel update on failure so a
		// transient blip doesn't blank a successfully-rendered
		// cached thread view. That cached view did not mark the
		// thread (see FromCache), so mark it now from what the user
		// is looking at; with no cached replies on screen there is
		// nothing they have seen to mark.
		if m.Replies == nil {
			if replies := a.threadPanel.Replies(); newestMarkableReplyTS(replies) != "" {
				return a.markOpenThreadRead(channelID, m.ThreadTS, replies), true
			}
			return nil, true
		}
		parentMsg := a.threadPanel.ParentMsg()
		// Permalink-opened threads start with a stub parent (TS only),
		// and a thread opened from a reply row may carry the wrong row
		// as parent. The fetch that produced this msg also wrote the
		// full thread to cache — backfill the parent row from there.
		// Threads-view opens build the parent from the list summary,
		// which has text but no formatted time — take just that field.
		if parentMsg.Text == "" || parentMsg.Timestamp == "" || parentMsg.TS != m.ThreadTS {
			if cached := a.threads.CacheRead(ids.ChannelID(channelID), ids.ThreadTS(m.ThreadTS)); len(cached) > 0 && (cached[0].Text != "" || cached[0].Subtype != "" || len(cached[0].Blocks) > 0) {
				if parentMsg.Text == "" || parentMsg.TS != m.ThreadTS {
					count := parentMsg.ReplyCount
					parentMsg = cached[0]
					if parentMsg.TS == m.ThreadTS {
						parentMsg.ReplyCount = max(parentMsg.ReplyCount, count)
					}
				} else if parentMsg.Timestamp == "" {
					parentMsg.Timestamp = cached[0].Timestamp
					// The summary a threads-list parent is built from has
					// no huddle room either.
					if cached[0].TS == parentMsg.TS {
						if parentMsg.HuddleRoom == nil {
							parentMsg.HuddleRoom = cloneHuddleRoom(cached[0].HuddleRoom)
						}
						// huddleStarterName keys on the huddle_thread subtype.
						if parentMsg.Subtype == "" {
							parentMsg.Subtype = cached[0].Subtype
						}
					}
				}
			}
		}
		// The open gate saw only a stub for an uncached parent. Now that
		// the real parent is known, a system notice with no replies (an
		// authoritative result that carries none) closes the panel again.
		// Loaded replies prove the thread, whatever the stale count says.
		if !m.FromCache && len(m.Replies) == 0 && !messages.CanOpenThread(parentMsg) {
			a.CloseThread()
			return a.cantReplyToNotice(), true
		}
		a.useKnownAuthorName(&parentMsg)
		a.useKnownAuthorNames(m.Replies)
		// Ephemeral replies already on screen are carried over: the
		// fetch never contains them, and opening a thread clears the
		// panel first, so any still shown belong to this thread.
		a.threadPanel.SetThread(parentMsg, keepEphemerals(m.Replies, a.threadPanel.Replies()), channelID, m.ThreadTS)
		if linkNav != nil {
			if string(linkNav.MessageTS) == m.ThreadTS {
				a.threadPanel.GoToTop()
				a.threadPanel.MoveUp() // the parent precedes the first reply
			} else {
				for i, reply := range a.threadPanel.Replies() {
					if reply.TS == string(linkNav.MessageTS) {
						a.threadPanel.SelectByIndex(i)
						break
					}
				}
			}
		}

		// Cached replies only render. Marking from them raced the
		// fetched result's mark with a cursor that may lag Slack:
		// the stale mark re-flagged the thread unread and, landing
		// last, persisted the stale cursor. See FromCache.
		if m.FromCache {
			return nil, true
		}
		return a.markOpenThreadRead(channelID, m.ThreadTS, m.Replies), true

	case ThreadsViewActivatedMsg:
		a.view = ViewThreads
		a.sidebar.SetThreadsActive()
		if !m.KeepFocus {
			a.focusedPanel = PanelMessages
		}
		var batch []tea.Cmd
		if a.activeTeamID != "" {
			threads := a.threads
			team := ids.TeamID(a.activeTeamID)
			// Activation is the sync's safety-net trigger (boot via
			// workspace-ready is the primary one). The implementation
			// throttles, so this fires unconditionally; it returns
			// immediately and refreshes the list via
			// ThreadsListDirtyMsg when a fetch lands, so the ListFetch
			// below still renders from cache first.
			batch = append(batch, func() tea.Msg {
				threads.EnsureSubscriptions(team)
				return nil
			})
			batch = append(batch, func() tea.Msg { return threads.ListFetch(team) })
		}
		// Activation is a single event -- fire the fetch immediately
		// so the right thread panel populates without artificial delay.
		if cmd := a.openSelectedThreadCmd(false); cmd != nil {
			batch = append(batch, cmd)
		}
		if len(batch) == 0 {
			return nil, true
		}
		return tea.Batch(batch...), true

	case ThreadsListLoadedMsg:
		if m.TeamID != a.activeTeamID {
			// The list cannot go on screen: the user has switched
			// away since the fetch was issued. It is still the tail
			// of a thread change dispatched while that workspace was
			// active, the switch did not recompute the rail
			// (reduceWorkspaceSwitched only swaps the channel list),
			// and the rail's thread half reads the rows this list was
			// read from -- so refresh the dot, or the change never
			// reaches it.
			a.notifyReadStateChanged()
			return nil, true
		}
		a.threadsView.SetSummaries(m.Summaries)
		a.threadsView.SetSubscriptionsAvailable(m.SubscriptionsAvailable)
		a.sidebar.SetThreadsUnreadCount(a.threadsView.UnreadCount())
		// The badge and the rail's thread half count the same query
		// (cache.ListSubscribedThreads); recompute the rail at the
		// moment the badge changes so the two cannot disagree for the
		// workspace the user is looking at.
		a.notifyReadStateChanged()
		if a.view != ViewThreads {
			return nil, true
		}
		// The user is in the open thread. If it has left the list (it was
		// unfollowed), the cursor is on another one now; opening that
		// would swap the thread out from under them.
		if a.focusedPanel == PanelThread && a.threadVisible {
			return nil, true
		}
		// List reload is a single event; if the dedup short-circuits
		// no fetch happens anyway. Don't add 200ms latency here.
		if cmd := a.openSelectedThreadCmd(false); cmd != nil {
			return cmd, true
		}
		return nil, true

	case ThreadsListDirtyMsg:
		// Team check first: a dirty message for another workspace must
		// not take the coalescing window from the active one.
		if m.TeamID != a.activeTeamID {
			// No fetch, the list is not on screen; but the rows the
			// sender changed are the rows the rail's thread half reads,
			// and for the subscription reconcile (boot, reconnect,
			// wake: ensureWorkspaceThreadSubs in cmd/slk) this is the
			// only signal an inactive workspace gets. It lands after
			// WorkspaceReadyMsg's refresh, so without this a thread
			// read elsewhere while slk was closed kept its dot until
			// an unrelated event.
			a.notifyReadStateChanged()
			return nil, true
		}
		// Drop it if a refresh is already waiting: that fetch has not
		// run yet, so it will see this change too. Senders do not
		// coalesce among themselves — a thread being read produces one
		// from the thread_marked handler per auto-mark on top of the
		// one scheduleThreadsDirty schedules per reply, and each
		// uncoalesced delivery is another ListSubscribedThreads query.
		if a.threadsListFetchScheduled {
			return nil, true
		}
		a.threadsListFetchScheduled = true
		team := a.activeTeamID
		d := a.threadsDirtyDebounce
		if d == 0 {
			d = defaultThreadsDirtyDebounce
		}
		return tea.Tick(d, func(time.Time) tea.Msg {
			return threadsListFetchMsg{teamID: team}
		}), true

	case threadsListFetchMsg:
		// Cleared before either return so the window always reopens.
		// Leaving it set when the team check below drops the fetch
		// would freeze the threads list for the rest of the session.
		a.threadsListFetchScheduled = false
		if m.teamID != a.activeTeamID {
			return nil, true
		}
		threads := a.threads
		team := ids.TeamID(a.activeTeamID)
		return func() tea.Msg { return threads.ListFetch(team) }, true

	case SendThreadReplyMsg:
		a.selfSend.BeginSend(m.ChannelID)
		a.recordEmojiInText(m.Text)
		// Instant-display: append an optimistic placeholder to the
		// thread panel immediately, before the chat.postMessage HTTP
		// round-trip. Mirrors the SendMessageMsg path; see there for
		// the LocalTS / swap-or-remove contract and the
		// mrkdwn.Convert rationale.
		localTS := a.selfSend.NextLocalTS()
		optimisticText := m.Text
		block := mrkdwn.Convert(m.Text)
		if block != nil {
			optimisticText = blockkit.RichTextToMrkdwn(blockkit.RichTextBlock{Elements: block.Elements})
		}
		if a.threadVisible && m.ThreadTS == a.threadPanel.ThreadTS() && m.ChannelID == a.threadPanel.ChannelID() {
			a.threadPanel.AddReply(messages.MessageItem{
				TS:        localTS,
				UserID:    a.currentUserID,
				UserName:  a.userNameFor(a.currentUserID),
				Text:      optimisticText,
				Timestamp: a.nowFormatted(),
				ThreadTS:  m.ThreadTS,
			})
			// Sending is the user's own action: show the reply even if
			// they were scrolled up.
			a.threadPanel.GoToBottom()
		}
		// Broadcast ("Also send to #channel"): the reply will also
		// land in the parent channel feed as a thread_broadcast row.
		// The self-send dedup (selfSend.RecordSent in
		// ThreadReplySentMsg) suppresses the WS echo, so the only
		// way the feed shows the row promptly is this optimistic
		// add + the swap in ThreadReplySentMsg below.
		if m.Broadcast {
			for _, mm := range a.modelsForChannel(m.ChannelID) {
				mm.AppendMessage(messages.MessageItem{
					TS:        localTS,
					UserID:    a.currentUserID,
					UserName:  a.userNameFor(a.currentUserID),
					Text:      optimisticText,
					Timestamp: a.nowFormatted(),
					ThreadTS:  m.ThreadTS,
					Subtype:   "thread_broadcast",
				})
				// Sending is the user's own action: show the broadcast
				// even if they were scrolled up.
				mm.GoToBottom()
			}
		}
		threads := a.threads
		chID := ids.ChannelID(m.ChannelID)
		ts := ids.ThreadTS(m.ThreadTS)
		text := m.Text
		broadcast := m.Broadcast
		return func() tea.Msg {
			result := threads.SendReply(chID, ts, text, broadcast)
			switch r := result.(type) {
			case ThreadReplySentMsg:
				r.LocalTS = localTS
				return r
			case ThreadReplySendFailedMsg:
				r.LocalTS = localTS
				r.Broadcast = broadcast
				return r
			}
			return result
		}, true

	case ThreadReplySentMsg:
		// chat.postMessage for the thread reply landed. If a
		// "local:..." placeholder is in the thread panel from the
		// instant-display path (SendThreadReplyMsg above), swap it
		// for the authoritative message; otherwise fall back to
		// UpsertSelfSentReply.
		//
		// Note: the internal Slack flannel WebSocket does not always
		// echo self-posted thread replies as a plain "message" event,
		// so we cannot rely on the WS echo alone -- the HTTP response
		// must apply all the side effects (parent reply count, threads
		// dirty) here.
		a.selfSend.EndSend(m.ChannelID)
		if m.Message.TS == "" {
			return nil, true
		}
		a.selfSend.RecordSent(m.Message.TS)
		// Update the thread panel whenever the visible thread
		// matches, regardless of activeChannelID. When a thread is
		// opened from the threads view, activeChannelID is not
		// switched to the thread's channel, so gating on it here
		// meant the user's own reply was sent to Slack but never
		// appended locally -- they had to leave and re-enter the
		// thread to see it.
		if a.threadVisible && m.ThreadTS == a.threadPanel.ThreadTS() && m.ChannelID == a.threadPanel.ChannelID() {
			if !a.threadPanel.SwapLocalSentReply(m.LocalTS, m.Message) {
				a.threadPanel.UpsertSelfSentReply(m.Message)
			}
		}
		// Broadcast: also land the authoritative message in the
		// channel feed, swapping the optimistic thread_broadcast
		// placeholder added in SendThreadReplyMsg. Mirrors
		// MessageSentMsg's swap-or-upsert contract.
		if m.Broadcast {
			for _, mm := range a.modelsForChannel(m.ChannelID) {
				item := cloneMessageItem(m.Message)
				if !mm.SwapLocalSent(m.LocalTS, item) {
					mm.UpsertSelfSent(item)
				}
			}
		}
		for _, mm := range a.modelsForChannel(m.ChannelID) {
			mm.IncrementReplyCount(m.ThreadTS, m.Message.TS, m.Message.UserID)
		}
		if c := a.scheduleThreadsDirty(); c != nil {
			return c, true
		}
		return nil, true

	case ThreadReplySendFailedMsg:
		// chat.postMessage for the thread reply failed; roll back
		// the optimistic placeholder. Mirrors MessageSendFailedMsg.
		// For broadcasts, also roll back the thread_broadcast row
		// optimistically added to the channel feed.
		a.selfSend.EndSend(m.ChannelID)
		if a.threadVisible && m.ThreadTS == a.threadPanel.ThreadTS() && m.ChannelID == a.threadPanel.ChannelID() && m.LocalTS != "" {
			a.threadPanel.RemoveLocalSentReply(m.LocalTS)
		}
		if m.Broadcast && m.LocalTS != "" {
			for _, mm := range a.modelsForChannel(m.ChannelID) {
				mm.RemoveLocalSent(m.LocalTS)
			}
		}
		if cmd := a.sendFailedCmd(m.ChannelID, m.Reason); cmd != nil {
			return cmd, true
		}
		reason := m.Reason
		return func() tea.Msg {
			return statusbar.SendFailedMsg{Reason: reason}
		}, true
	}
	return nil, false
}

// newestMarkableReplyTS returns the ts of the newest reply a read
// cursor may land on, or "" when there is none. Ephemeral replies are
// skipped: Slack never returns them from conversations.replies, so a
// cursor on one would sit behind a message Slack does not know.
func newestMarkableReplyTS(replies []messages.MessageItem) string {
	for i := len(replies) - 1; i >= 0; i-- {
		if !replies[i].Ephemeral && replies[i].TS != "" {
			return replies[i].TS
		}
	}
	return ""
}

// markOpenThreadRead marks the open thread read up to the newest of
// replies, the replies the user has now seen. Server-side:
// subscriptions.thread.mark with the latest reply ts (or the parent ts
// when the thread has no replies); the returned cmd persists the cursor
// and reports back as ThreadMarkedLocalMsg. Local-side: clear the Unread
// flag in the threads-list view and refresh the sidebar's threads-row
// badge so the UI reflects the change immediately, regardless of which
// path (messages pane or threads view) opened the thread.
func (a *App) markOpenThreadRead(channelID, threadTS string, replies []messages.MessageItem) tea.Cmd {
	latestTS := threadTS
	if t := newestMarkableReplyTS(replies); t != "" {
		latestTS = t
	}
	var cmd tea.Cmd
	if channelID != "" && threadTS != "" {
		cmd = teaCmd(a.threads.Mark(
			ids.ChannelID(channelID),
			ids.ThreadTS(threadTS),
			ids.MessageTS(latestTS),
		))
		if cmd != nil {
			// Record BEFORE the cmd runs, i.e. before the mark is
			// issued: Slack's thread_marked broadcast races the
			// mark's own HTTP response, and this is the mark whose
			// echo would otherwise wipe the landmark the user just
			// opened the thread to read. Mark only builds the cmd,
			// so nothing has been sent yet and this record cannot
			// lose that race. A nil cmd means no mark will be
			// issued (no active workspace), hence no echo to
			// suppress. See selfMarkDedup.
			a.selfThreadMarks.record(selfMarkKey{
				channelID: channelID, threadTS: threadTS, ts: latestTS,
			})
		}
	}
	// Optimistic local recompute so the badge updates immediately
	// rather than waiting on the round-trip. MarkByThreadTSReadAt
	// sets Unread = summary.LastReplyTS > latestTS, so it usually
	// clears the flag; but it re-derives rather than clears, so it
	// can also set it. That happens when the summary knows a newer
	// reply than this fetch returned (LastReplyTS > latestTS), in
	// which case the thread really is still unread and stays
	// flagged. ThreadMarkedLocalMsg reconciles this against the
	// cursor Slack accepted on success; a rejected mark leaves
	// state untouched and heals on the next list refresh.
	if a.threadsView.MarkByThreadTSReadAt(channelID, threadTS, latestTS) {
		a.sidebar.SetThreadsUnreadCount(a.threadsView.UnreadCount())
	}
	return cmd
}
