// internal/ui/reducer_channels.go
//
// Channel-lifecycle reducer for App.Update (Phase 4j).
//
// Owns the nine Update arms that drive the channel-selection
// lifecycle and channel-list mutations:
//
//	ChannelSelectedMsg            - user picked a channel: reset
//	                                view state, mark visit,
//	                                dispatch by cache freshness
//	                                tier (fresh / verify-in-bg /
//	                                spinner).
//	MessagesLoadedMsg             - initial messages fetch landed:
//	                                replace pane contents (nil =
//	                                network failure, keep cache).
//	OlderMessagesLoadedMsg        - history backfill landed:
//	                                prepend (anchor-validated: dropped
//	                                if the buffer was replaced
//	                                mid-flight).
//	ChannelMarkedRemoteMsg        - WS echo of a remote mark:
//	                                apply locally.
//	ChannelMarkedReadMsg          - optimistic mark-read echo:
//	                                refresh sidebar read state.
//	ChannelMembershipMsg          - membership fetch landed:
//	                                push to the cache used by
//	                                mention picker / DM resolution.
//	ChannelJoinedMsg              - finder-driven join succeeded:
//	                                add to sidebar + open it.
//	ChannelJoinFailedMsg          - finder-driven join failed:
//	                                log warning (toast TBD).
//	ChannelMessagingCapabilityMsg - app/bot DM send probe landed:
//	                                disable compose if unsendable.
//	channelSearchDebounceMsg      - finder typing paused: issue one
//	                                channels/search for the query
//	                                the user stopped on.
//	RemoteChannelsFoundMsg        - that search answered: merge the
//	                                non-joined matches into the
//	                                finder, unless superseded.
//
// Free reducer (not controller-absorbed): these arms cooperate on
// the sidebar, messagepane, statusbar, channelFinder, navHistory,
// editController, threadPanel close, compose state, and the
// channels service. No single existing controller owns all of
// that cross-section.
//
// Helpers (cancelEdit, CloseThread, clearSelections, SetChannels,
// SetChannelMembership, notifyReadStateChanged, applyChannelMarkEcho,
// userNameFor, nowFormatted) stay on App; the reducer calls them via
// `a`. The upload-in-progress toast goes through toastWithClear.
//
// Image and avatar ready messages reach several panes, so reducer_io.go
// handles them instead of tying them to the channel lifecycle.
package ui

import (
	"log"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/debuglog"
	"github.com/gammons/slk/internal/ids"
	imgpkg "github.com/gammons/slk/internal/image"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/sidebar"
)

var reduceChannels reducerFunc = func(a *App, msg tea.Msg) (tea.Cmd, bool) {
	switch m := msg.(type) {
	case ChannelSelectedMsg:
		// A link join's selection belongs to the jump that started it.
		// A newer jump may have replaced it: drop the whole selection
		// before any completion hook can clear the newer target.
		if m.LinkSeq != 0 && m.LinkSeq != a.linkSeq {
			debuglog.General("channel-selected: dropping stale link selection %s seq=%d current=%d", m.ID, m.LinkSeq, a.linkSeq)
			return nil, true
		}
		if m.TeamID != "" && m.TeamID != a.activeTeamID {
			// Queued in a workspace the user has since left.
			return nil, true
		}
		if m.LinkSeq == 0 {
			// An ordinary channel pick supersedes an archive-link join
			// still in flight: its result must not open the joined
			// channel afterward.
			a.linkSeq++
			a.joiningChannel = ""
		}
		// A channel selection is a new position: an around-fetch still
		// running for the channel left behind must not later open its
		// old thread over this one and take focus. (The permalink jump
		// itself dispatches its own fetch after this, with a fresh
		// sequence.)
		a.cancelAroundFetch()
		refused := a.compose.Uploading() || a.threadCompose.Uploading()
		cmd, fetchFired := reduceChannelSelected(a, m)
		cmd = tea.Batch(cmd, a.closeOffscreenActionPrompt())
		if a.imgProtocol == imgpkg.ProtoSixel && !a.sixelInitialClearScheduled {
			// Sixel pixels belong to the old conversation. Clear them
			// after the new frame has settled, or they stay as black
			// blocks over the new one. Delay so the clear cannot land
			// after the new images were painted.
			a.sixelInitialClearScheduled = true
			cmd = tea.Batch(cmd, tea.Tick(700*time.Millisecond, func(time.Time) tea.Msg {
				return sixelInitialClearMsg{}
			}))
		}
		if refused {
			// reduceChannelSelected refused the switch, so a pending
			// jump to this channel must not complete — not against
			// another channel still on screen, and not in place when
			// the target is the active channel.
			if a.pendingLinkNav != nil && string(a.pendingLinkNav.ChannelID) == m.ID {
				a.pendingLinkNav = nil
			}
			return cmd, true
		}
		if m.Type == "app" {
			// An app DM may publish a Home tab; fetch it while the
			// messages load. Fetching is what decides the view: the
			// reducer switches to ViewAppHome only when one arrives.
			//
			// A navigation to a specific message or thread keeps the
			// messages on screen: the Home tab is fetched for t, but
			// must not hide the message the jump is landing on.
			landOnMessage := false
			if nav := a.pendingLinkNav; nav != nil && string(nav.ChannelID) == m.ID {
				landOnMessage = nav.MessageTS != "" || nav.ThreadTS != ""
			}
			cmd = tea.Batch(cmd, a.fetchAppHomeCmd(a.activeTeamID, m.ID, m.Name, !landOnMessage))
		} else {
			a.clearAppHome()
		}
		// Permalink completion. !fetchFired means no MessagesLoadedMsg
		// is coming (tier-1 fresh cache), so complete authoritatively
		// now — otherwise the pending nav would leak and could later
		// hijack the selection.
		// When a fetch WAS fired, defer to the authoritative
		// MessagesLoadedMsg completion and only do a best-effort select
		// here.
		if nav := a.completePendingLinkNav(m.ID, !fetchFired); nav != nil {
			cmd = tea.Batch(cmd, nav)
		}
		return cmd, true

	case ChannelMessagingCapabilityMsg:
		if a.unsendableChannels == nil {
			a.unsendableChannels = map[string]bool{}
		}
		a.unsendableChannels[m.ChannelID] = !m.CanSend
		// The verdict is recorded for every channel (thread replies
		// consult it); only the active channel's composer state follows
		// it.
		if m.ChannelID == a.activeChannelID {
			// A read-only mark from a failed send outlives the probe.
			a.syncComposeDisabled("probe")
			if cmd := a.dropInsertIfComposeDisabled(); cmd != nil {
				return cmd, true
			}
		}
		return nil, true

	case MessagesLoadedMsg:
		// Distinguish the three cases of the fetcher's nil-vs-[]
		// contract:
		//   nil       -> network failure, keep cached render
		//   []        -> channel is genuinely empty, replace with empty
		//   non-empty -> authoritative replace
		if m.ChannelID == a.channelFetchInFlight {
			a.channelFetchInFlight = ""
		}
		var kind string
		switch {
		case m.Messages == nil:
			kind = "nil_keep_cache"
		case len(m.Messages) == 0:
			kind = "empty_replace"
		default:
			kind = "full_replace"
		}
		debuglog.Cache("MessagesLoadedMsg: channel=%s active=%s kind=%s count=%d",
			m.ChannelID, a.activeChannelID, kind, len(m.Messages))
		// The fetcher marked the channel read on its own goroutine and
		// reported the ts here; record it on this one so the echo does
		// not overwrite the pre-mark LastReadTS installed below. Empty
		// for loads that issued no mark. Recorded before the no-window
		// early return: slk sent the mark either way, and a window may
		// open before the echo lands. See selfMarkDedup.
		a.selfMarks.record(selfMarkKey{channelID: m.ChannelID, ts: m.MarkedTS})
		// Fan out to every window viewing the channel, focused or
		// not (Phase 3).
		models := a.modelsForChannel(m.ChannelID)
		if len(models) == 0 {
			return nil, true // no window views this channel — stale fetch
		}
		if m.ChannelID == a.activeChannelID {
			a.statusbar.SetSyncing(false)
		}
		a.useKnownAuthorNames(m.Messages)
		for _, mm := range models {
			mm.SetLoading(false)
			mm.SetLastReadTS(m.LastReadTS)
			// nil Messages from the fetcher signals network FAILURE,
			// not an empty channel (empty channels return
			// []messages.MessageItem{}). On failure, preserve whatever
			// the cache already rendered so a transient blip doesn't
			// blank a working view. The Slack-side fetcher logs the
			// error before returning nil. cloneMessageItems gives each
			// window its own copy — two same-channel windows must not
			// alias one slice (in-place model writes would cross-leak).
			// Ephemerals already on screen are carried over: the fetch
			// never contains them, and they belong to this channel
			// (a channel switch clears the pane before its fetch lands).
			if m.Messages != nil {
				mm.SetMessages(keepEphemerals(cloneMessageItems(m.Messages), mm.Messages()))
			}
		}
		// Authoritative permalink completion: this is the freshest
		// data we'll get for this channel. Focused-window semantics
		// (completePendingLinkNav selects in a.messagepane), so keep
		// the legacy active-channel gate.
		if m.ChannelID == a.activeChannelID {
			var cmds []tea.Cmd
			if cmd := a.completePendingLinkNav(m.ChannelID, true); cmd != nil {
				cmds = append(cmds, cmd)
			}
			if !a.sixelInitialClearScheduled {
				a.sixelInitialClearScheduled = true
				cmds = append(cmds, tea.Tick(700*time.Millisecond, func(time.Time) tea.Msg {
					return sixelInitialClearMsg{}
				}))
			}
			return tea.Batch(cmds...), true
		}
		return nil, true

	case OlderMessagesLoadedMsg:
		debuglog.Cache("OlderMessagesLoadedMsg: channel=%s active=%s anchor=%s count=%d",
			m.ChannelID, a.activeChannelID, m.AnchorTS, len(m.Messages))
		// Always clear the per-channel in-flight flag — even when no
		// window views the channel anymore — or scroll-backfill stays
		// permanently disabled after navigating away mid-fetch.
		delete(a.fetchingOlder, m.ChannelID)
		a.useKnownAuthorNames(m.Messages)
		for _, mm := range a.modelsForChannel(m.ChannelID) {
			mm.SetLoading(false)
			if m.AnchorTS != mm.OldestTS() {
				// This window's buffer was replaced mid-flight (e.g. by
				// a jump-to-message FetchAround): the block is anchored
				// to the OLD buffer's oldest message and prepending it
				// would produce an out-of-order/duplicated buffer. Skip
				// just this window; siblings with the original buffer
				// still want the block.
				debuglog.Cache("OlderMessagesLoadedMsg: channel=%s anchor=%s != oldest=%s (buffer replaced, dropping for window)",
					m.ChannelID, m.AnchorTS, mm.OldestTS())
				continue
			}
			mm.PrependMessages(cloneMessageItems(m.Messages))
		}
		return nil, true

	case MessagesAroundLoadedMsg:
		debuglog.Cache("MessagesAroundLoadedMsg: channel=%s active=%s count=%d err=%v",
			m.ChannelID, a.activeChannelID, len(m.Messages), m.Err)
		if m.Seq != 0 && m.Seq != a.aroundSeq {
			// A newer jump cancelled the fetch this answers; it must not
			// swap the pane or open the old reply's thread.
			debuglog.Cache("MessagesAroundLoadedMsg: seq=%d is not current (%d), dropping", m.Seq, a.aroundSeq)
			return nil, true
		}
		linkJump := a.permalinkAroundChannel != "" &&
			a.permalinkAroundChannel == m.ChannelID &&
			a.permalinkAroundTS == m.TargetTS
		if a.permalinkAroundChannel != "" && !linkJump {
			// The jump this result answers was replaced by a newer one
			// in the same channel. Applying it would swap the pane to
			// the older target's window and open the older thread.
			debuglog.Cache("MessagesAroundLoadedMsg: channel=%s target=%s is not the pending jump (%s/%s), dropping",
				m.ChannelID, m.TargetTS, a.permalinkAroundChannel, a.permalinkAroundTS)
			return nil, true
		}
		if a.permalinkAroundChannel == "" && a.pendingLinkNav != nil {
			// The newer jump is still resolving and has not dispatched
			// its own around-fetch yet, so it has no marker for the
			// check above. A result for a different target belongs to
			// the jump it replaced, which started before this one.
			if p := a.pendingLinkNav; p.MessageTS != "" && string(p.MessageTS) != m.TargetTS {
				debuglog.Cache("MessagesAroundLoadedMsg: channel=%s target=%s belongs to a replaced jump (pending %s), dropping",
					m.ChannelID, m.TargetTS, p.MessageTS)
				return nil, true
			}
		}
		if linkJump {
			a.permalinkAroundChannel = ""
			a.permalinkAroundTS = ""
		}
		if m.ChannelID != a.activeChannelID {
			return nil, true // stale: user navigated away
		}
		if m.Err != nil || len(m.Messages) == 0 {
			if linkJump && m.ThreadTS != "" {
				// Channel history never contains a thread reply; a
				// cached row is the one place its parent is known.
				return a.reopenLinkAsThread(m), true
			}
			return func() tea.Msg { return ToastMsg{Text: "Failed to load history around message"} }, true
		}
		// Confirm the target is actually in the fetched window BEFORE
		// replacing the buffer: a failed jump must keep the user's
		// current position (spec error table), not strand them in an
		// unrelated window.
		found := false
		for _, msg := range m.Messages {
			if msg.TS == m.TargetTS {
				found = true
				break
			}
		}
		if !found {
			if linkJump && m.ThreadTS != "" {
				return a.reopenLinkAsThread(m), true
			}
			return func() tea.Msg { return ToastMsg{Text: "Message not found in loaded history"} }, true
		}
		a.useKnownAuthorNames(m.Messages)
		merged := mergeAroundWithNewer(m.Messages, a.messagepane.Messages())
		a.messagepane.SetMessages(merged)
		a.messagepane.SelectByTS(m.TargetTS)
		return nil, true

	case ChannelMarkedRemoteMsg:
		// Echo path: may be slk's own mark coming back. See
		// applyChannelMarkEcho.
		a.applyChannelMarkEcho(m.ChannelID, m.TS, m.UnreadCount)
		return nil, true

	case ChannelMarkedReadMsg:
		debuglog.Cache("ChannelMarkedReadMsg: channel=%s active=%s (optimistic clear)",
			m.ChannelID, a.activeChannelID)
		a.notifyReadStateChanged()
		return nil, true

	case ChannelMembershipMsg:
		if m.TeamID == "" || m.TeamID == a.activeTeamID {
			a.SetChannelMembership(m.ChannelID, m.MemberIDs)
		}
		return nil, true

	case ChannelJoinedMsg:
		// A join can outlive the workspace it started in. Folding its
		// channel into the sidebar now would pollute another
		// workspace's list and replace the conversation on screen.
		if m.TeamID != "" && m.TeamID != a.activeTeamID {
			return nil, true
		}
		// Add the newly-joined channel to the sidebar (so it shows
		// up in the regular list) and mark it joined in the finder.
		// Then dispatch a ChannelSelectedMsg to open it.
		newItem := sidebar.ChannelItem{
			ID:   m.ID,
			Name: m.Name,
			Type: "channel",
		}
		items := a.sidebar.Items()
		// Avoid double-add if a presence/list event raced ahead.
		alreadyInSidebar := false
		for _, it := range items {
			if it.ID == m.ID {
				alreadyInSidebar = true
				break
			}
		}
		if !alreadyInSidebar {
			items = append(items, newItem)
			a.SetChannels(items)
		}
		a.channelFinder.MarkJoined(m.ID)
		if m.LinkSeq != 0 && m.LinkSeq != a.linkSeq {
			// A newer jump replaced this one. The joined channel belongs
			// in the sidebar, but opening it would undo the new
			// destination.
			return nil, true
		}
		a.sidebar.SelectByID(m.ID)
		id, name, seq := m.ID, m.Name, m.LinkSeq
		team := m.TeamID
		if team == "" {
			team = a.activeTeamID
		}
		return func() tea.Msg {
			// ChannelJoinedMsg only fires for public channels via
			// the channel finder; type is always "channel".
			return ChannelSelectedMsg{ID: id, Name: name, Type: "channel", TeamID: team, LinkSeq: seq}
		}, true

	case ChannelJoinFailedMsg:
		if m.TeamID != "" && m.TeamID != a.activeTeamID {
			// The join ran in a workspace the user has left; its
			// failure is not this screen's to report.
			return nil, true
		}
		if m.LinkSeq != 0 && m.LinkSeq != a.linkSeq {
			// A newer jump owns the screen now; the old join's failure
			// is not this screen's to report either.
			return nil, true
		}
		log.Printf("warning: failed to join channel %s: %v", m.Name, m.Err)
		// A permalink navigation that joined this channel cannot
		// complete now; drop it rather than let a later load of the
		// same channel pick up a stale target.
		linkJoin := false
		if p := a.pendingLinkNav; p != nil && string(p.ChannelID) == m.ID {
			linkJoin = true
			a.pendingLinkNav = nil
		}
		if a.joiningChannel == m.ID {
			a.joiningChannel = ""
		}
		// A join can be refused (a private channel the user cannot enter,
		// one deleted since the mention was written). Say so: a click
		// that ends in silence reads as a broken link.
		name := m.Name
		if name == "" {
			name = m.ID
		}
		text := "Could not join #" + name
		if m.Err != nil {
			text += ": " + m.Err.Error()
		}
		toast := toastWithClear(a, text, 4*time.Second)
		if !linkJoin {
			return toast, true
		}
		// The link was the only thing that would have opened a channel
		// in this workspace (a cross-workspace jump clears the active
		// channel first): leave the user on a real conversation rather
		// than an empty pane with a disconnected composer.
		if restore := a.restoreChannelAfterFailedJoin(); restore != nil {
			return tea.Batch(toast, restore), true
		}
		return toast, true

	case ChannelStarSetMsg:
		key := m.TeamID + "\x00" + m.ChannelID
		// A reply that no longer matches the channel's latest request
		// was superseded by a newer one; its outcome is the newer
		// request's business. (0 means the reply carries no number.)
		if m.Seq != 0 && m.Seq != a.starSeqs[key] {
			return nil, true
		}
		// The request ran in a workspace the user has since left: the
		// sidebar on screen is another workspace's, and its rows are
		// not this reply's to touch. The bookkeeping still settles, and
		// the echo has already applied the engine-side state that
		// workspace's next activation renders.
		if m.TeamID != "" && m.TeamID != a.activeTeamID {
			delete(a.starSnapshots, key)
			return nil, true
		}
		if m.Err != nil {
			// Slack refused: restore the row's pre-request state, not
			// the opposite of the request (a /star on an already
			// starred channel that fails must not read as un-starred).
			// Slack holds no intermediate state, and the engine-side
			// SectionStore and cache are only written on success, so
			// the row is all there is to undo.
			if snap, pending := a.starSnapshots[key]; pending {
				a.sidebar.SetItemStarState(m.ChannelID, snap.starred, snap.section)
				delete(a.starSnapshots, key)
			} else {
				a.sidebar.SetItemStarred(m.ChannelID, !m.Starred)
			}
			a.syncHeaderStar()
			return toastWithClear(a, "Couldn't set star: "+m.Err.Error(), 3*time.Second), true
		}
		delete(a.starSnapshots, key)
		return nil, true

	case channelSearchDebounceMsg:
		// The typing has stopped. Anything older than the current
		// generation is a keystroke the user has already typed past.
		if m.gen != a.pendingChannelSearchGen || m.query == "" {
			return nil, true
		}
		channels := a.channels
		team, gen, query := a.activeTeamID, m.gen, m.query
		return func() tea.Msg {
			return RemoteChannelsFoundMsg{
				TeamID: team,
				Query:  query,
				Gen:    gen,
				Items:  channels.SearchRemote(query),
			}
		}, true

	case RemoteChannelsFoundMsg:
		// Drop answers to a superseded query or to a workspace the
		// user has since switched away from: SetBrowseable replaces
		// the whole non-joined set, so a late arrival would visibly
		// overwrite the list under the cursor.
		if m.TeamID != a.activeTeamID || m.Gen != a.pendingChannelSearchGen {
			return nil, true
		}
		a.channelFinder.SetBrowseable(m.Items)
		return nil, true
	}
	return nil, false
}

// retargetActiveChannel points the App's active-channel context
// (activeChannelID, typing throttle, compose targets, statusbar) at
// the given channel and fires the async membership fetch. Factored
// out of reduceChannelSelected so window-focus changes — which swap
// per-window models without re-running channel selection (Phase 3)
// — can reuse it. Selection-only semantics (nav-history push,
// RecordVisit, thread close, tiered cache load, mark-read) stay in
// the reducer.
func (a *App) retargetActiveChannel(id, name, chType string) tea.Cmd {
	a.activeChannelID = id
	a.sidebar.SetActiveChannelID(id)
	// The header glyph shows the NEW channel's star; retarget is the
	// shared path every focus change and channel switch goes through,
	// so the sync lives here rather than at each call site.
	a.syncHeaderStar()
	// Sendable unless a failed send marked this channel read-only, its
	// DM peer is deactivated or an earlier probe found it unsendable;
	// the probe fired below overwrites the last.
	debuglog.General("compose: channel selected channel=%s chType=%s readOnlyMark=%v deactivated=%v unsendable=%v",
		id, chType, a.readOnlyChannels[id], a.peerDeactivated(id), a.unsendableChannels[id])
	a.syncComposeDisabled("channel_switch")
	// A caller may have entered insert mode first (reopening a DM); the
	// hidden composer must not keep taking keys.
	dropCmd := a.dropInsertIfComposeDisabled()
	a.typingOut.ResetThrottle() // reset typing throttle for new channel
	a.compose.SetChannel(name)
	a.compose.SetActiveChannel(id)
	a.compose.SetDraftContext(a.activeTeamID, id, "")
	// Fire the membership fetcher on a fresh goroutine so it can't
	// block the Update loop. Fire-and-forget -- results arrive
	// later via ChannelMembershipMsg. main.go's MembershipFetch
	// closure ultimately calls Membership.EnsureFresh which invokes
	// bubbletea Program.Send via pushSnapshot, and bubbletea v2's
	// program channel is unbuffered: a Send from inside Update
	// would deadlock waiting for the same goroutine to receive.
	// See manager.go's EnsureFresh docs and the deadlock-regression
	// test in app_test.go.
	{
		channels := a.channels
		channelID := ids.ChannelID(id)
		go channels.MembershipFetch(channelID)
	}
	a.statusbar.SetChannel(name)
	a.statusbar.SetChannelType(chType)
	// Clear any syncing indicator stranded by an in-flight tier-2
	// verify fetch: the SetSyncing(false) in the MessagesLoadedMsg arm
	// is gated on the then-active channel, so a focus change away from
	// the verifying channel would otherwise leave the glyph stuck.
	// Safe for the selection path too — all three tiers set syncing
	// explicitly right after this retarget runs.
	a.statusbar.SetSyncing(false)
	// Only an app/bot DM can reject a send outright.
	if chType == "app" {
		return tea.Batch(dropCmd, teaCmd(a.channels.MessagingCapability(ids.ChannelID(id))))
	}
	return dropCmd
}

// reduceChannelSelected handles ChannelSelectedMsg. Extracted from
// the reduceChannels dispatch switch because the arm is ~120 lines
// with three tiered cache-freshness branches.
//
// Returns (cmd, fetchFired) where fetchFired reports whether a network
// message-fetch was dispatched (i.e. a MessagesLoadedMsg will follow).
// The permalink-completion hook uses !fetchFired as its `authoritative`
// flag.
// restoreChannelAfterFailedJoin opens a real conversation in the active
// workspace when a permalink join was the only thing that would have
// opened one: a cross-workspace jump clears the active channel first,
// and the pending link made workspace restore skip its usual channel.
// Prefers where the user was last, else the first conversation row.
func (a *App) restoreChannelAfterFailedJoin() tea.Cmd {
	if a.activeChannelID != "" {
		return nil
	}
	items := a.sidebar.Items()
	chosen := sidebar.ChannelItem{}
	if saved := a.lastChannelByTeam[a.activeTeamID]; saved != "" {
		for _, it := range items {
			if it.ID == saved {
				chosen = it
				break
			}
		}
	}
	if chosen.ID == "" {
		for _, it := range items {
			switch it.Type {
			case "channel", "private", "dm", "group_dm", "app":
				chosen = it
			}
			if chosen.ID != "" {
				break
			}
		}
	}
	if chosen.ID == "" {
		return nil
	}
	id, name, chType, team := chosen.ID, chosen.Name, chosen.Type, a.activeTeamID
	seq := a.linkSeq
	return func() tea.Msg {
		// Tag the fallback with the jump that asked for the failed
		// join: if a newer jump starts before this lands, the receiver
		// drops it instead of mistaking it for a fresh user pick.
		return ChannelSelectedMsg{ID: id, Name: name, Type: chType, TeamID: team, LinkSeq: seq}
	}
}

func reduceChannelSelected(a *App, m ChannelSelectedMsg) (tea.Cmd, bool) {
	// Capture the position the user is LEAVING before CloseThread and
	// clearSelections below discard the outgoing selection: the history
	// records where the user was at the moment of departure, not where
	// they arrived. Reading the panes after the teardown would yield an
	// empty position that still looks like a valid channel-level entry.
	departing := a.currentPosition()
	if a.compose.Uploading() || a.threadCompose.Uploading() {
		return toastWithClear(a, "Upload in progress", 2*time.Second), false
	}
	// Perf instrumentation: wall-clock the synchronous portion of the
	// channel-switch reducer. This covers everything up to and including
	// the tier decision, but NOT the subsequent View() (which triggers
	// messages.buildCache / sidebar.buildCache and is already instrumented
	// separately). The big synchronous cost inside this arm is
	// a.channels.ReadCache -> loadCachedMessages's SQLite N+1; the
	// loadCachedMessages [perf] line will attribute that.
	var perfStart time.Time
	var tier string
	if debuglog.Enabled() {
		perfStart = time.Now()
		defer func() {
			debuglog.Perf("reduceChannelSelected channel=%s name=%q tier=%s total=%s",
				m.ID, m.Name, tier, time.Since(perfStart))
		}()
	}
	a.cancelEdit()
	// Picking a channel always exits the Threads view.
	a.view = ViewChannels
	a.sidebar.ClearActiveView()
	a.lastOpenedChannelID = ""
	a.lastOpenedThreadTS = ""
	// Close thread panel when switching channels. A switch made from
	// the thread composer in insert mode (a slash command such as
	// /open, with stay_in_insert_after_send on) carries insert mode to
	// the channel composer, the only one left; retargetActiveChannel
	// below drops it again if that composer is disabled.
	threadInsert := a.mode.composing() && a.focusedPanel == PanelThread && a.threadVisible
	a.CloseThread()
	a.clearSelections()
	// Search state is per-channel: drop highlights, match list, and
	// the status-line segment on every switch.
	a.clearActiveSearch()
	// Move focus to the messages pane so the user can immediately
	// j/k through messages, react, open threads, etc. without first
	// having to Tab/h-l out of the sidebar after picking a channel.
	// [sidebar] enter_keeps_focus keeps it in the list instead.
	if !m.KeepFocus {
		a.focusedPanel = PanelMessages
	}
	// Update local finder ordering immediately so the next Ctrl+T
	// sees this channel at the top of the recents.
	now := time.Now().Unix()
	a.channelFinder.UpdateLastVisited(m.ID, now)
	// Persist the visit (SQLite write + WorkspaceContext map update)
	// asynchronously via main.go's recorder closure.
	a.channels.RecordVisit(ids.ChannelID(m.ID))
	if !m.FromHistory {
		// Fold the departing position into the entry being left (it
		// was recorded channel-only on arrival), then push the
		// ARRIVING channel exactly as the pre-position history did.
		// Pushing the departure instead would leave the current
		// location absent from the stack, so the cursor would sit one
		// behind and Ctrl+H would skip a channel.
		a.navHistory.UpdateCurrent(a.activeTeamID, departing)
		a.navHistory.Push(a.activeTeamID, Location{
			TeamID:    ids.TeamID(a.activeTeamID),
			ChannelID: ids.ChannelID(m.ID),
		})
	}
	a.presence.setChannelHeader(a, a.messagepane, m.Name, m.ID)
	a.messagepane.SetChannelType(m.Type)

	// Close any open mention picker before switching channels.
	// SetUsers replaces the user list but does NOT re-run the
	// picker's filter, so an open picker would render the previous
	// channel's matches until the user typed or moved. CloseMention
	// is nil-safe (no-op when already closed).
	a.compose.CloseMention()
	a.threadCompose.CloseMention()

	var insertFocus tea.Cmd
	if threadInsert {
		insertFocus = a.compose.Focus()
	}
	retargetCmd := tea.Batch(insertFocus, a.retargetActiveChannel(m.ID, m.Name, m.Type))
	// Record the applied selection on the focused window so window
	// focus changes can retarget to it (see internal/ui/windows.go).
	a.setFocusedWindowChannel(m.ID, m.Name, m.Type)

	cached := a.channels.ReadCache(ids.ChannelID(m.ID))
	syncedAt := a.channels.SyncedAt(ids.ChannelID(m.ID))
	age := time.Duration(0)
	if syncedAt > 0 {
		age = time.Since(time.Unix(syncedAt, 0))
	}
	debuglog.Cache("ChannelSelectedMsg: channel=%s name=%q cache_hit_count=%d synced_at=%d age_ms=%d",
		m.ID, m.Name, len(cached), syncedAt, age.Milliseconds())

	fetchCmd := func() tea.Cmd {
		channels := a.channels
		chID, chName := ids.ChannelID(m.ID), m.Name
		debuglog.Cache("ChannelSelectedMsg: channel=%s firing background network fetch", m.ID)
		return func() tea.Msg { return channels.Fetch(chID, chName) }
	}

	switch {
	case syncedAt > 0 && age < cacheFreshThreshold:
		// Tier 1: provably fresh (cache was just synced). Render
		// whatever we have (cached can legitimately be empty here
		// -- e.g., a channel verified empty within the last 30s).
		// Mark-as-read if non-empty. No fetch.
		a.messagepane.SetLoading(false)
		a.messagepane.SetMessages(cached)
		a.statusbar.SetSyncing(false)
		debuglog.Cache("ChannelSelectedMsg: channel=%s tier=1_fresh", m.ID)
		tier = "1_fresh"
		if len(cached) == 0 {
			return retargetCmd, false
		}
		channels := a.channels
		chID := ids.ChannelID(m.ID)
		latestTS := ids.MessageTS(cached[len(cached)-1].TS)
		// Record before issuing: Slack echoes this mark back as
		// channel_marked, and applying that echo would drag the
		// divider off the pre-entry cursor. See selfMarkDedup.
		a.selfMarks.record(selfMarkKey{channelID: m.ID, ts: string(latestTS)})
		// MarkRead produces ChannelMarkedReadMsg, NOT MessagesLoadedMsg,
		// so no authoritative permalink completion will follow.
		return tea.Batch(retargetCmd, func() tea.Msg { return channels.MarkRead(chID, latestTS) }), false

	case len(cached) > 0:
		// Tier 2: cache exists, verify in background. Covers
		// (a) syncedAt > 0 with age >= 30s (any age -- we render
		//     and verify rather than blanking the pane),
		// (b) syncedAt == 0 (freshness unknown; could be a prior
		//     session's cache or an un-wired reader). Always
		//     render + fire fetch + show indicator so the user
		//     knows it's being checked.
		a.messagepane.SetLoading(false)
		a.messagepane.SetMessages(cached)
		a.statusbar.SetSyncing(true)
		debuglog.Cache("ChannelSelectedMsg: channel=%s tier=2_verify", m.ID)
		tier = "2_verify"
		a.channelFetchInFlight = m.ID
		return tea.Batch(retargetCmd, fetchCmd()), true

	default:
		// Tier 3: no cache at all (genuine cold-start,
		// never-visited channel). Spinner + fetch.
		a.messagepane.SetLoading(true)
		a.messagepane.SetMessages(nil)
		a.statusbar.SetSyncing(false)
		debuglog.Cache("ChannelSelectedMsg: channel=%s tier=3_spinner", m.ID)
		tier = "3_spinner"
		a.channelFetchInFlight = m.ID
		return tea.Batch(retargetCmd, spinnerTickCmd(), fetchCmd()), true
	}
}

// mergeAroundWithNewer keeps messages already loaded after a fetched
// around-window when a jump lands on an older message (search navigation,
// permalink, mark). The around-window replaces the buffer so history can
// load around the target, but dropping newer loaded messages left the pane
// unable to move down past the target (and later messages vanished).
//
// Messages at or before the fetched window's newest TS stay authoritative
// from the fetched slice. Existing messages newer than the window are
// appended, deduped by TS (a pending local send can sit after real
// messages). When the window and the existing tail do not connect, this
// can leave an unpageable gap; that is still better than discarding the
// already-loaded newest messages.
func mergeAroundWithNewer(fetched, existing []messages.MessageItem) []messages.MessageItem {
	if len(fetched) == 0 || len(existing) == 0 {
		return fetched
	}
	last := fetched[len(fetched)-1].TS
	if last == "" {
		return fetched
	}
	seen := make(map[string]struct{}, len(fetched))
	for i := range fetched {
		if ts := fetched[i].TS; ts != "" {
			seen[ts] = struct{}{}
		}
	}
	out := make([]messages.MessageItem, len(fetched), len(fetched)+4)
	copy(out, fetched)
	for i := range existing {
		ts := existing[i].TS
		if ts <= last || ts == "" {
			continue
		}
		if _, ok := seen[ts]; ok {
			continue
		}
		seen[ts] = struct{}{}
		out = append(out, existing[i])
	}
	return out
}
