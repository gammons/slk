// internal/ui/reducer_links.go
//
// Link-open routing (issue #62 + in-app permalink navigation).
//
// OpenLinkMsg is the single place every link open flows through:
//   - Slack archive permalinks whose subdomain matches the active
//     workspace AND whose channel resolves via ChannelService.Lookup
//     navigate in-app: dispatch ChannelSelectedMsg, then complete via
//     pendingLinkNav once the channel's messages are loaded (select
//     the target ts, or open the thread panel for thread_ts links).
//   - Everything else opens in the OS browser (a.browserOpener).
//
// Completion hooks live in reducer_channels.go (ChannelSelectedMsg
// and MessagesLoadedMsg arms call completePendingLinkNav).
package ui

import (
	"context"
	"strconv"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	xansi "github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"

	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/slackurl"
	"github.com/gammons/slk/internal/ui/messages"
)

// pendingLinkNav is the not-yet-completed tail of an in-app permalink
// navigation. Thread targets survive until both cache and fetch complete.
// The embedded Location is the target (ThreadTS non-empty: select within
// the thread panel); the rest is load-tracking state.
type pendingLinkNav struct {
	Location
	threadOpened bool
	loadsDone    int
	fetchApplied bool
	fromTodo     bool // invalidated with the to-do list's workspace scope
}

// openConversationInfo is one entry of App.openedConversations.
type openConversationInfo struct {
	name   string
	chType string
	// byID marks a conversation opened from a permalink by its ID:
	// one of those is never in the workspace's list, so navigation
	// must fall back to this record. A conversation that WAS listed
	// and turned stale does not set it: the history walk keeps
	// dropping such entries.
	byID bool
}

// Only permalink loads carry this envelope; ordinary thread refreshes must
// not inherit a pending target. nav also identifies superseded requests.
type permalinkThreadResultMsg struct {
	nav           *pendingLinkNav
	result        tea.Msg
	authoritative bool
	loads         int
}

func (p *pendingLinkNav) wrapThreadLoad(cmd tea.Cmd, authoritative bool, loads int) tea.Cmd {
	return func() tea.Msg {
		var result tea.Msg
		if cmd != nil {
			result = cmd()
		}
		if batch, ok := result.(tea.BatchMsg); ok {
			// openThreadPanel batches an optional cache command followed by
			// the authoritative fetch. Keep them concurrent, but tag their
			// results so a late cache response cannot undo the fetch.
			wrapped := make([]tea.Cmd, len(batch))
			for i, child := range batch {
				wrapped[i] = p.wrapThreadLoad(child, authoritative && i == len(batch)-1, len(batch))
			}
			return tea.Batch(wrapped...)()
		}
		return permalinkThreadResultMsg{nav: p, result: result, authoritative: authoritative, loads: loads}
	}
}

var reduceLinks reducerFunc = func(a *App, msg tea.Msg) (tea.Cmd, bool) {
	if m, ok := msg.(OpenSlackLinkMsg); ok {
		a.dismissForExternalOpen()
		return a.openFinderPermalink(m.URL), true
	}
	if dropped, ok := msg.(finderPermalinkDroppedMsg); ok {
		// The workspace switch the finder asked for produced nothing.
		// A newer paste has its own request; leave that one waiting.
		if a.pendingFinderPermalink == nil || dropped.Seq != a.pendingFinderPermalink.seq {
			return nil, true
		}
		a.clearFinderPermalink()
		return tea.Batch(a.browserOpener(dropped.URL), a.cancelJoinForBrowser()), true
	}
	m, ok := msg.(OpenLinkMsg)
	if !ok {
		return nil, false
	}
	// slk's own slack:// links (a #channel mention, say) never leave
	// the app and never go through the external-link confirmation.
	if cmd, handled := a.openInternalLink(m.URL); handled {
		return cmd, true
	}
	if !m.Confirmed && !opensWithoutConfirm(m.URL) {
		// file:, ssh: and the like hand the target to the OS launcher, and
		// the sender chose the label, so show the real target first.
		url := m.URL
		budget, lines, width := a.linkBudget()
		// Hard-wrap the line to the body width so the prompt's word wrap
		// moves nothing and the budget is exact. As a safety net against any
		// difference between displayTarget's measure and the renderer's, shrink
		// the budget until the wrapped body fits the room it has.
		var body string
		for tries := 0; ; tries++ {
			if budget < minDisplayBudget || tries > 8 {
				// No room to show where the link goes, so do not offer to open it.
				return toastWithClear(a, "Terminal too small to confirm this link", 3*time.Second), true
			}
			body = xansi.Hardwrap("Open "+displayTarget(url, budget)+"?", width, true)
			if strings.Count(body, "\n")+1 <= lines {
				break
			}
			budget -= max(1, budget/10)
		}
		a.openConfirmPrompt("Open link?", body, func() tea.Msg {
			return OpenLinkMsg{URL: url, Confirmed: true}
		})
		return nil, true
	}
	// A clicked Slack permalink may belong to another connected
	// workspace (a shared DM shows links with the workspace that owns
	// them). Reuse the paste path so the workspace switch happens
	// before the in-app jump; non-Slack links still go to the browser.
	return a.openFinderPermalink(m.URL), true
}

// maxDisplayBudget caps how many cells of a link target the prompt shows.
const maxDisplayBudget = 200

// minDisplayBudget is the least room worth confirming in: below it the
// prompt could not show a scheme, a host and a file name together. Only a body
// of no lines (lines <= 0) falls below it; one line gives a budget of about 29
// cells.
const minDisplayBudget = 16

// linkBudget is how many cells of the target fit in the confirm prompt at
// the current terminal size: its real body lines and width, less room for
// "Open " and "?" and one cell a line that a wide rune can leave unused when
// the line is hard-wrapped (see reduceLinks). It also returns the lines and
// width it was computed from.
func (a *App) linkBudget() (budget, lines, width int) {
	a.prepareConfirmPrompt()
	lines, width = a.confirmPrompt.BodyRoom("Open link?")
	return min(maxDisplayBudget, lines*width-6-lines), lines, width
}

// displayTarget is what the confirm prompt shows for a link target. Every
// non-printable rune (controls, DEL, bidi and other format runes) becomes a
// visible escape, so the sender cannot hide or reorder part of the target.
// A target wider than displayBudget keeps its head (scheme and host) and its
// tail (file name) with the middle elided. The opener still gets the exact URL.
func displayTarget(rawURL string, budget int) string {
	// Escape first so format runes (ZWJ, bidi) are ASCII before clusters are
	// formed, then measure whole grapheme clusters the way the prompt draws
	// them (a base rune plus VS16 is two cells, not one).
	var esc strings.Builder
	for _, r := range rawURL {
		if !unicode.IsPrint(r) && r != ' ' {
			q := strconv.QuoteToASCII(string(r))
			esc.WriteString(q[1 : len(q)-1])
			continue
		}
		esc.WriteRune(r)
	}
	var parts []string
	var widths []int
	total := 0
	for rest := esc.String(); rest != ""; {
		cluster, tail, _, _ := uniseg.FirstGraphemeClusterInString(rest, -1)
		w := xansi.StringWidth(cluster)
		parts = append(parts, cluster)
		widths = append(widths, w)
		total += w
		rest = tail
	}
	if total <= budget {
		return strings.Join(parts, "")
	}
	headBudget, tailBudget := budget*11/20, budget*8/20
	head, hw := 0, 0
	for head < len(parts) && hw+widths[head] <= headBudget {
		hw += widths[head]
		head++
	}
	tail, tw := len(parts), 0
	for tail > head && tw+widths[tail-1] <= tailBudget {
		tw += widths[tail-1]
		tail--
	}
	return strings.Join(parts[:head], "") + "…" + strings.Join(parts[tail:], "")
}

// opensWithoutConfirm reports whether rawURL has a scheme that opens a
// browser or mail/phone app: http, https, mailto or tel.
func opensWithoutConfirm(rawURL string) bool {
	scheme, _, ok := strings.Cut(rawURL, ":")
	if !ok {
		return false
	}
	switch strings.ToLower(scheme) {
	case "http", "https", "mailto", "tel":
		return true
	}
	return false
}

// routeLink decides between in-app navigation and the browser.
func (a *App) routeLink(rawURL string) tea.Cmd {
	// A local jump supersedes any paste still waiting for another
	// workspace's switch; that switch's late result must not navigate
	// its older link over this one. Every local jump path reaches here
	// or applyLocation, including a forwarded permalink's Enter.
	a.clearFinderPermalink()
	pl, ok := slackurl.Parse(rawURL)
	if !ok || !a.permalinkBelongsToActiveWorkspace(pl) {
		return tea.Batch(a.browserOpener(rawURL), a.cancelJoinForBrowser())
	}
	loc := Location{
		TeamID:    ids.TeamID(a.activeTeamID),
		ChannelID: pl.ChannelID,
		MessageTS: pl.MessageTS,
		ThreadTS:  pl.ThreadTS,
	}
	cmd, ok := a.applyLocation(loc, false)
	if ok {
		return cmd
	}
	id := string(pl.ChannelID)
	switch {
	// A public channel the sidebar does not hold (one the user is not
	// in, resolved only from the link) is joined first, the same as a
	// clicked #channel mention; the join folds it into the sidebar and
	// the channel load completes the pending navigation.
	case id != "" && id[0] == 'C':
		name := a.channelNames[id]
		team := a.activeTeamID
		seq := a.linkSeq
		a.joiningChannel = id
		a.pendingLinkNav = &pendingLinkNav{Location: Location{
			TeamID:    ids.TeamID(team),
			ChannelID: pl.ChannelID,
			MessageTS: pl.MessageTS,
			ThreadTS:  pl.ThreadTS,
		}}
		channels := a.channels
		return func() tea.Msg {
			var msg tea.Msg
			if channels != nil {
				msg = channels.Join(ids.TeamID(team), ids.ChannelID(id), name)
			} else {
				msg = ChannelSelectedMsg{ID: id, Name: name, Type: "channel", TeamID: team, LinkSeq: seq}
			}
			// Stamp the workspace and the jump the join was started
			// in: a switch or a newer jump while it ran must not let
			// this result take the user away from where they went.
			switch m := msg.(type) {
			case ChannelJoinedMsg:
				m.TeamID = team
				m.LinkSeq = seq
				return m
			case ChannelJoinFailedMsg:
				m.TeamID = team
				m.LinkSeq = seq
				return m
			}
			return msg
		}
	// A DM or group DM can be absent from the sidebar and cache (a
	// Grid-shared conversation) while the permalink target is still
	// readable. A D ID is a DM; a G ID is either a group DM or a private
	// channel, which the ID alone does not tell apart, so ask the server
	// for the kind before labelling the conversation. The fetch fills
	// the messages either way.
	case id != "" && (id[0] == 'D' || id[0] == 'G'):
		seq := a.linkSeq
		a.pendingLinkNav = &pendingLinkNav{Location: loc}
		team := a.activeTeamID
		channels := a.channels
		return func() tea.Msg {
			chType := unknownConversationType(id)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if info, err := channels.Info(ctx, ids.TeamID(team), ids.ChannelID(id)); err == nil && info.Type != "" {
				chType = info.Type
			}
			// The conversation may not be in the name map (a
			// Grid-shared DM); show its ID rather than an empty header
			// until the fetched messages arrive. LinkSeq lets the
			// receiver drop this answer if a newer jump replaced it
			// while the server was asked; the target lets it re-arm the
			// navigation if an unrelated channel load cleared it.
			return ChannelSelectedMsg{
				ID: id, Name: id, Type: chType, TeamID: team, LinkSeq: seq,
				LinkMessageTS: string(loc.MessageTS), LinkThreadTS: string(loc.ThreadTS),
			}
		}
	}
	return tea.Batch(a.browserOpener(rawURL), a.cancelJoinForBrowser())
}

// unknownConversationType is the kind an unknown conversation ID falls
// back to when the server cannot say: D is a DM, G may be a group DM or
// a private channel.
func unknownConversationType(id string) string {
	if id != "" && id[0] == 'G' {
		return "group_dm"
	}
	return "dm"
}

// reopenLinkAsThread completes a permalink jump whose target is a thread
// reply: channel history never contains replies, so the cached thread
// parent (MessagesAroundLoadedMsg.ThreadTS) opens the thread instead of
// reporting the message missing.
func (a *App) reopenLinkAsThread(m MessagesAroundLoadedMsg) tea.Cmd {
	a.pendingLinkNav = &pendingLinkNav{Location: Location{
		TeamID:    ids.TeamID(a.activeTeamID),
		ChannelID: ids.ChannelID(m.ChannelID),
		MessageTS: ids.MessageTS(m.TargetTS),
		ThreadTS:  ids.ThreadTS(m.ThreadTS),
	}}
	return a.completePendingLinkNav(m.ChannelID, true)
}

// applyLocation is the single applier every in-app jump flows through
// — a permalink, a mark, or a history walk. It records loc as the
// pending navigation and dispatches the channel switch, so
// completePendingLinkNav can finish once the target channel's messages
// land (or immediately when the channel is already active). ok=false
// means loc's channel could not be resolved and nothing was started;
// while an upload is in flight nothing is started either, and the
// returned cmd is the "Upload in progress" toast with ok=true;
// callers that need a fallback (routeLink's browser opener, a mark-jump
// toast) branch on ok. A nil cmd with ok=true is a completed navigation
// (e.g. SelectByTS selected the message in the already-active channel),
// not a failure.
//
// fromHistory marks the synthesized ChannelSelectedMsg so the reducer
// does not record the walk as a new visit — history walks must not
// grow the stack. It also forces the ChannelSelectedMsg path even when
// the target channel is already active: a walk is a navigation between
// recorded positions, not an in-place jump, so it always goes through
// the channel-switch pipeline (a same-channel walk is reachable in
// production when stale entries between two same-channel entries are
// skipped and dropped). Direct jumps (permalinks, marks) keep the
// in-place completion so re-selecting the current channel does not
// reload it.
func (a *App) applyLocation(loc Location, fromHistory bool) (tea.Cmd, bool) {
	if a.compose.Uploading() || a.threadCompose.Uploading() {
		return toastWithClear(a, "Upload in progress", 2*time.Second), true
	}
	// A new jump supersedes any delayed result from an older one, a
	// link join still bringing in a channel, any around-fetch that
	// never answered, and any `/` search still in flight: its jump
	// would bump linkSeq and strand the join this jump started, and
	// its reply would keep the status bar busy after this jump moved
	// the user. clearActiveSearch bumps the search generation itself.
	a.linkSeq++
	a.clearFinderPermalink()
	a.joiningChannel = ""
	a.cancelAroundFetch()
	a.clearActiveSearch()
	name, chType, found := a.channels.Lookup(loc.ChannelID)
	if !found {
		// A conversation opened by ID from a permalink (a Grid-shared DM)
		// is never in the workspace's list; what the App learned when it
		// was selected still lets navigation reopen it.
		known, seen := a.openedConversations[string(loc.ChannelID)]
		if !seen || known.name == "" {
			return nil, false
		}
		name, chType = known.name, known.chType
	}
	a.pendingLinkNav = &pendingLinkNav{Location: loc}
	// A channel-only location (a channel mark) always reopens: the buffer
	// may be an older permalink window that never reaches the newest message.
	channelOnly := loc.MessageTS == "" && loc.ThreadTS == ""
	if !fromHistory && !channelOnly && string(loc.ChannelID) == a.activeChannelID {
		// Already viewing the channel; unless its fetch is still
		// running (below), the loaded buffer is as good as it gets,
		// so complete authoritatively right now.
		//
		// This path skips ChannelSelectedMsg, and with it the view and
		// focus reset that arm performs (reducer_channels.go). Without
		// doing it here, a jump taken from the Threads list or with the
		// thread panel focused moves the selection in a pane the user
		// is not looking at, and reads as "nothing happened". A
		// thread-bearing location re-focuses the thread panel below,
		// via openThreadForPermalink.
		a.view = ViewChannels
		a.sidebar.ClearActiveView()
		if a.threadVisible {
			// ChannelSelectedMsg closes the thread panel on every
			// channel switch, and the in-place path has to as well —
			// otherwise a channel-level jump lands the selection in
			// the messages pane while the thread the user was reading
			// stays open beside it. A thread-bearing location reopens
			// the correct thread below, via openThreadForPermalink.
			a.CloseThread()
		}
		a.focusedPanel = PanelMessages
		// With the channel's fetch still running, the cached buffer
		// is not final: select now, and keep the target so the
		// MessagesLoadedMsg arm re-applies it after the load.
		authoritative := a.channelFetchInFlight != a.activeChannelID
		return a.completePendingLinkNav(a.activeChannelID, authoritative), true
	}
	id, n, t, team := string(loc.ChannelID), name, chType, a.activeTeamID
	seq := a.linkSeq
	return func() tea.Msg {
		// Tag the selection with the jump that queued it: if a newer
		// jump starts before this lands, the receiver drops it instead
		// of mistaking it for a fresh user pick and cancelling that
		// newer jump.
		return ChannelSelectedMsg{ID: id, Name: n, Type: t, FromHistory: fromHistory, TeamID: team, LinkSeq: seq}
	}, true
}

// cancelAroundFetch drops any around-fetch still in flight. Clearing
// the marker and bumping the sequence makes a late result get dropped
// instead of swapping the pane or opening an old thread, whoever
// superseded the jump.
func (a *App) cancelAroundFetch() {
	a.permalinkAroundChannel = ""
	a.permalinkAroundTS = ""
	a.aroundSeq++
}

// completePendingLinkNav finishes (or drops) the pending permalink
// navigation for channelID. authoritative=true means "no more message
// data is coming for this channel" — if the target ts still isn't in
// the buffer, dispatch ChannelService.FetchAround to load a history
// window centered on the target instead of waiting.
//
// Called from: applyLocation (already-active channel, authoritative),
// reduceChannels' ChannelSelectedMsg arm (cache render, best-effort),
// and reduceChannels' MessagesLoadedMsg arm (authoritative).
func (a *App) completePendingLinkNav(channelID string, authoritative bool) tea.Cmd {
	p := a.pendingLinkNav
	if p == nil {
		return nil
	}
	if string(p.ChannelID) != channelID || (p.TeamID != "" && string(p.TeamID) != a.activeTeamID) {
		if a.joiningChannel != "" && string(p.ChannelID) == a.joiningChannel &&
			(p.TeamID == "" || string(p.TeamID) == a.activeTeamID) {
			// The join is still bringing the target channel in; a load
			// for the channel the user is leaving must not cancel the
			// navigation that selects the linked message once it lands.
			return nil
		}
		// The user navigated somewhere unrelated before the link
		// target finished loading; the pending nav is stale.
		a.joiningChannel = ""
		a.pendingLinkNav = nil
		return nil
	}
	// A load for the join's target: the channel is here.
	a.joiningChannel = ""
	if p.threadOpened {
		// A channel history refresh must not reopen/reset the thread while
		// its own cache/fetch commands are still completing.
		return nil
	}
	if p.MessageTS == "" && p.ThreadTS == "" {
		// Channel-only location: the channel is already (being)
		// opened and there is nothing to select or open on top of it.
		// Permalinks and search hits always carry a message ts, so
		// only history walks produce this — and FetchAround with an
		// empty ts would be a bogus request.
		a.pendingLinkNav = nil
		return nil
	}
	a.view = ViewChannels
	a.sidebar.ClearActiveView()
	a.lastOpenedChannelID = ""
	a.lastOpenedThreadTS = ""
	a.focusedPanel = PanelMessages
	if p.ThreadTS != "" {
		p.TeamID = ids.TeamID(a.activeTeamID)
		knownReply := p.MessageTS != "" && string(p.MessageTS) != string(p.ThreadTS)
		parent := a.permalinkThreadParent(string(p.ChannelID), string(p.ThreadTS), knownReply)
		if !authoritative && !messages.CanOpenThread(parent) {
			// A cache-only pass can see a stale reply count (0 for a
			// huddle). Stay armed without the "Can't reply to a system
			// message" toast; the authoritative pass decides.
			return nil
		}
		cmd := a.openThreadPanel(parent, string(p.ChannelID), string(p.ThreadTS))
		if !a.threadVisible || a.threadPanel.ThreadTS() != string(p.ThreadTS) {
			// Refused (a notice with no replies, an upload in progress):
			// leave the pending nav armed so the authoritative pass, which
			// carries the real reply count, can try again.
			if !authoritative {
				return cmd
			}
			// Authoritative refusal: keep the refusal's own command (the
			// toast) and still land the channel on the linked row.
			a.pendingLinkNav = nil
			if p.MessageTS != "" {
				a.messagepane.SelectByTS(string(p.MessageTS))
			}
			return cmd
		}
		p.threadOpened = true
		return p.wrapThreadLoad(cmd, true, 1)
	}
	if a.messagepane.SelectByTS(string(p.MessageTS)) {
		// Only forget the target once this is the freshest data we
		// will get. On a best-effort pass (the cache render, with a
		// network fetch still in flight) the selection is real but
		// temporary: the MessagesLoadedMsg arm calls SetMessages,
		// which resets the selection to the newest message. Clearing
		// here left nothing to re-apply, so the first jump into a
		// channel visibly landed on the target and then snapped to the
		// bottom a moment later. Keeping the pending makes the
		// authoritative pass re-select; it is idempotent.
		if authoritative {
			a.pendingLinkNav = nil
		}
		return nil
	}
	if authoritative {
		a.pendingLinkNav = nil
		a.permalinkAroundChannel = string(p.ChannelID)
		a.permalinkAroundTS = string(p.MessageTS)
		a.aroundSeq++
		seq := a.aroundSeq
		channels := a.channels
		chID, ts := p.ChannelID, p.MessageTS
		cmd := func() tea.Msg {
			msg := channels.FetchAround(chID, ts)
			if m, ok := msg.(MessagesAroundLoadedMsg); ok {
				m.Seq = seq
				return m
			}
			return msg
		}
		if p.fromTodo {
			return scopeTodoJump(a.todoScope(), cmd)
		}
		return cmd
	}
	return nil
}

// openThreadForPermalink opens the thread panel for a permalink that
// carried thread_ts. Unlike openThreadForSelectedMessage it does not
// require the parent message to be in the pane buffer (mirrors
// openSelectedThreadCmd, which builds the parent from a summary):
// the parent row is taken from the loaded buffer or the thread cache
// when available, else a minimal stub that the ThreadRepliesLoadedMsg
// handler backfills from cache once the fetch lands.
//
// knownReply is true when the caller's target is itself a reply of the
// thread (its ts differs from threadTS), which proves the thread has
// replies whatever a cached parent's reply_count says: that count is often
// 0 for a huddle (an edit or a live reply never updates it), and the
// open-thread gate would otherwise refuse the thread.
func (a *App) openThreadForPermalink(channelID, threadTS string, knownReply bool) tea.Cmd {
	return a.openThreadPanel(a.permalinkThreadParent(channelID, threadTS, knownReply), channelID, threadTS)
}

// permalinkThreadParent builds the parent row openThreadForPermalink opens
// (see there for the sources and the knownReply rule). Split out so a
// best-effort pass can ask messages.CanOpenThread before committing to the
// open, which toasts on refusal.
func (a *App) permalinkThreadParent(channelID, threadTS string, knownReply bool) messages.MessageItem {
	parent := messages.MessageItem{TS: threadTS, ThreadTS: threadTS}
	if channelID == a.activeChannelID {
		for _, m := range a.messagepane.Messages() {
			if m.TS == threadTS {
				parent = m
				break
			}
		}
	}
	if parent.Text == "" {
		if cached := a.threads.CacheRead(ids.ChannelID(channelID), ids.ThreadTS(threadTS)); len(cached) > 0 && cached[0].TS == threadTS {
			// Live replies raise only the pane's count, never the cache's,
			// so keep the larger of the two.
			count := parent.ReplyCount
			parent = cached[0]
			parent.ReplyCount = max(parent.ReplyCount, count)
		}
	}
	if knownReply && parent.ReplyCount < 1 {
		parent.ReplyCount = 1
	}

	return parent
}

// dismissForExternalOpen clears what is on screen before a jump that
// comes from outside the TUI (`slk --open`), the way Esc would: nothing
// shown belongs to that jump, and an overlay left drawn would cover the
// destination or keep taking keys. The image preview and the confirm
// prompt are drawn independently of the mode, so SetMode alone does not
// close them. A dismissed prompt is declined; queued action dialogs stay
// queued.
func (a *App) dismissForExternalOpen() {
	a.preview.Close()
	if a.confirmPrompt.IsVisible() {
		a.confirmPrompt.Close()
		a.clearShownPrompt()
	}
	if a.mode == ModeOpenSlackLink {
		a.clearSlackLink()
	}
	if a.mode != ModeNormal {
		a.SetMode(ModeNormal)
	}
}
