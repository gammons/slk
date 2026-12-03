// Package threadsview is the UI model for the "Threads" panel: a vertical
// list of threads the user is involved in, sourced from core.ThreadSummary.
//
// The model is purely presentation: callers (typically the App layer) push
// new summaries via SetSummaries whenever the cache produces a fresh ranking,
// and read SelectedSummary / Selected to drive panel switching when the user
// activates a row.
package threadsview

import (
	"slices"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ui/cardlist"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/styles"
	"github.com/gammons/slk/internal/usergroups"
)

// cardContentLines is the height of a short thread card: header, one
// preview line, footer. cardStride adds the blank separator. Wrapped
// previews are taller. ClickAt uses this stride before the first View.
const (
	cardContentLines = 3
	cardStride       = cardContentLines + 1
)

// previewID is one thread. measuredPreview is the styled parent text
// for one generation of the name maps and one theme version. Wrapping
// is cardlist's.
type previewID struct {
	channel, ts string
}

type measuredPreview struct {
	text  string
	names int
	theme int64
	body  string
}

// Local styles (kept package-private so we don't pollute the shared styles
// package for one panel). Built from the shared color tokens so theme
// changes still propagate via styles.Apply().
func mutedStyle() lipgloss.Style {
	return lipgloss.NewStyle().Foreground(styles.TextMuted)
}

func unreadDotStyle() lipgloss.Style {
	return lipgloss.NewStyle().Foreground(styles.Primary).Bold(true)
}

// channelNameStyle themes the channel name in a thread card so it remains
// readable on light themes (where the default foreground is dark on a dark
// Background panel). Uses the theme's primary/link color, mirroring the
// sidebar's "channel link" convention.
func channelNameStyle() lipgloss.Style {
	return lipgloss.NewStyle().Foreground(styles.Primary).Bold(true)
}

// borderInvisStyle is the unselected card's left gutter. The shared
// card list draws the same border; this stays for the transparent-border test.
func borderInvisStyle() lipgloss.Style {
	return lipgloss.NewStyle().
		BorderStyle(styles.InvisibleLeftBorder()).BorderLeft(true).
		BorderForeground(styles.Background).
		BorderBackground(styles.Background)
}

// Model holds the threads-list state.
type Model struct {
	summaries    []core.ThreadSummary
	userNames    map[string]string
	channelNames map[string]string
	userGroups   map[string]string
	selfUserID   string

	selected int
	focused  bool

	// rows is the shared card list (the same one Drafts uses).
	rows cardlist.Model

	// subscriptionsAvailable tracks whether Slack's
	// subscriptions.thread.list call succeeded most recently. When
	// false, View renders a one-line "Threads list unavailable"
	// banner above the list/empty-state. Default is true (optimistic).
	subscriptionsAvailable bool

	// layoutGen bumps when name maps change the preview text. sumGen
	// bumps when the summary list changes. A reply reuses the styled
	// parent text and only rebuilds card positions.
	layoutGen int
	sumGen    int
	measured  map[previewID]measuredPreview

	version int64
}

// New creates an empty Model. userNames is the user-id -> display-name map
// used to resolve mention IDs in the parent-text preview and the author /
// last-reply-by fields. selfUserID is the current user's ID; rows whose
// author / replier is selfUserID render as "me".
func New(userNames map[string]string, selfUserID string) Model {
	if userNames == nil {
		userNames = map[string]string{}
	}
	return Model{
		userNames:              userNames,
		selfUserID:             selfUserID,
		channelNames:           map[string]string{},
		subscriptionsAvailable: true,
	}
}

// Version returns a counter that increments any time View() output could
// change. App's panel-output cache uses this to reuse rendered frames.
func (m *Model) Version() int64 { return m.version }

func (m *Model) dirty() { m.version++ }

// invalidateLayout marks the name maps stale. Cached preview lines are
// keyed by this generation, so the next layout remeasures them. A reply
// does not call it: the parent text is unchanged, and only the card
// positions are rebuilt.
func (m *Model) invalidateLayout() { m.layoutGen++ }

// SetUserNames replaces the user id -> display name map. No-op (no version
// bump) when the new map has the same length and the same key/value pairs as
// the current one — required so the App-level panel cache (app.go:4068-4093)
// can hit on idle re-renders.
func (m *Model) SetUserNames(names map[string]string) {
	if names == nil {
		names = map[string]string{}
	}
	if stringMapsEqual(m.userNames, names) {
		return
	}
	m.userNames = names
	m.invalidateLayout()
	m.dirty()
}

// PatchUserName records a display name resolved after SetUserNames and
// bumps the version when a card shows that user (as author, last
// replier, or a <@id> mention in the preview). The map is normally the
// App's shared one, which already holds the name, so the bump is decided
// by the cards rather than by a map change; unrelated names, which
// resolve in bursts, cost no re-render.
func (m *Model) PatchUserName(userID, displayName string) {
	if userID == "" {
		return
	}
	if m.userNames == nil {
		m.userNames = map[string]string{}
	}
	m.userNames[userID] = displayName
	mention := "<@" + userID
	shown := false
	mentioned := false
	for _, s := range m.summaries {
		// A <@id> mention and a bare slack://user link both draw the
		// resolved name, so a longer name can change the wrap. A
		// labeled link keeps its label. An author or replier name
		// only changes the one-line header or footer.
		if strings.Contains(s.ParentText, mention) || messages.NamesDeepLink(s.ParentText, "user", userID) {
			mentioned = true
			shown = true
			break
		}
		if s.ParentUserID == userID || s.LastReplyBy == userID {
			shown = true
		}
	}
	if !shown {
		return
	}
	if mentioned {
		m.invalidateLayout()
	}
	m.dirty()
}

// stringMapsEqual reports whether two map[string]string have identical
// contents. Used by SetUserNames and SetChannelNames to short-circuit Set*
// calls with unchanged input so the App-level panel cache can hit on idle
// re-renders.
//
// Hand-rolled (rather than reflect.DeepEqual) because this runs on the render
// hot path — every threadsview render checks it. Please don't "simplify" this
// to reflect.DeepEqual without re-benchmarking.
func stringMapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		if vb, ok := b[k]; !ok || vb != va {
			return false
		}
	}
	return true
}

// SetChannelNames sets the channel ID -> name map used to resolve bare
// <#CHANNELID> mentions. No-op when the new map matches the current one.
func (m *Model) SetChannelNames(names map[string]string) {
	if names == nil {
		names = map[string]string{}
	}
	if stringMapsEqual(m.channelNames, names) {
		return
	}
	m.channelNames = names
	m.invalidateLayout()
	m.dirty()
}

// SetUserGroups sets the workspace-scoped usergroup ID -> handle map used
// to resolve bare <!subteam^SID> mentions in thread previews. No-op when
// the new map matches the current one.
func (m *Model) SetUserGroups(groups map[string]string) {
	if usergroups.Equal(m.userGroups, groups) {
		return
	}
	copied := usergroups.Copy(groups)
	if copied == nil {
		copied = map[string]string{}
	}
	m.userGroups = copied
	m.invalidateLayout()
	m.dirty()
}

// SetSelfUserID updates the current user's ID. Used to render "me" labels.
func (m *Model) SetSelfUserID(id string) {
	if m.selfUserID != id {
		m.selfUserID = id
		m.dirty()
	}
}

// SetFocused marks whether the panel currently has keyboard focus. Stored
// here so the App can query it; rendering does not currently use it.
func (m *Model) SetFocused(f bool) {
	if m.focused != f {
		m.focused = f
		m.dirty()
	}
}

// Focused reports whether the panel currently has keyboard focus.
func (m *Model) Focused() bool { return m.focused }

// SetSubscriptionsAvailable records whether Slack's authoritative
// subscription state could be fetched most recently. false flips the
// "Threads list unavailable" banner on; true clears it.
func (m *Model) SetSubscriptionsAvailable(available bool) {
	if m.subscriptionsAvailable == available {
		return
	}
	m.subscriptionsAvailable = available
	m.dirty()
}

// SetSummaries replaces the list of thread summaries. If the previously-
// selected (channelID, threadTS) pair is still present in the new list, the
// selection follows it to its new position; otherwise the selection resets
// to the top.
//
// Identical contents are a no-op (no version bump, no re-snap): the list
// is reloaded on every thread reply and mark-read, usually unchanged, and
// each bump forces a full re-render of the panel.
func (m *Model) SetSummaries(s []core.ThreadSummary) {
	if slices.Equal(m.summaries, s) {
		return
	}
	prevCh, prevTS, hadSel := m.selectedKey()
	m.summaries = s

	newSel := 0
	if hadSel {
		for i, t := range s {
			if t.ChannelID == prevCh && t.ThreadTS == prevTS {
				newSel = i
				break
			}
		}
	}
	m.selected = newSel
	m.clampSelection()
	m.rows.Resnap()
	// Positions are rebuilt from the cached parent text. The parent
	// text did not change, so it is not rendered again.
	m.sumGen++
	m.bind()
	m.dirty()
}

// Summaries returns the current list of thread summaries.
func (m *Model) Summaries() []core.ThreadSummary { return m.summaries }

// SelectedIndex returns the selection cursor's position, or 0 when the list
// is empty.
func (m *Model) SelectedIndex() int { return m.selected }

// Selected returns the (channelID, threadTS) of the currently selected row,
// with ok=false if the list is empty.
func (m *Model) Selected() (channelID, threadTS string, ok bool) {
	s, ok := m.SelectedSummary()
	if !ok {
		return "", "", false
	}
	return s.ChannelID, s.ThreadTS, true
}

// SelectedSummary returns the currently selected ThreadSummary.
func (m *Model) SelectedSummary() (core.ThreadSummary, bool) {
	if len(m.summaries) == 0 || m.selected < 0 || m.selected >= len(m.summaries) {
		return core.ThreadSummary{}, false
	}
	return m.summaries[m.selected], true
}

// selectedKey returns the (channelID, threadTS) pair currently selected,
// with ok=false when the list is empty. Used by SetSummaries to re-anchor
// selection across re-rankings.
func (m *Model) selectedKey() (string, string, bool) {
	s, ok := m.SelectedSummary()
	if !ok {
		return "", "", false
	}
	return s.ChannelID, s.ThreadTS, true
}

// MoveDown advances the cursor by one row, clamping at the bottom.
func (m *Model) MoveDown() {
	if m.selected < len(m.summaries)-1 {
		m.selected++
		m.dirty()
	}
}

// MoveUp moves the cursor up by one row, clamping at zero.
func (m *Model) MoveUp() {
	if m.selected > 0 {
		m.selected--
		m.dirty()
	}
}

// GoToTop jumps to the first row.
func (m *Model) GoToTop() {
	if m.selected != 0 {
		m.selected = 0
		m.dirty()
	}
}

// GoToBottom jumps to the last row.
func (m *Model) GoToBottom() {
	if n := len(m.summaries); n > 0 && m.selected != n-1 {
		m.selected = n - 1
		m.dirty()
	}
}

// ScrollUp moves the viewport up n lines without changing the selection.
// Marks the current selection as already-snapped so the next View() leaves
// yOffset alone -- otherwise the snap would yank the viewport back to keep
// the (unchanged) selection visible, undoing the scroll. The next selection
// move (j/k/click) will re-snap naturally because snappedSelection != selected.
func (m *Model) ScrollUp(n int) {
	if n <= 0 {
		return
	}
	m.bind()
	m.rows.ScrollUp(n, m.selected)
	m.dirty()
}

// ScrollDown moves the viewport down n lines without changing the
// selection. View() clamps yOffset against the actual content height.
// Marks the current selection as already-snapped (see ScrollUp).
func (m *Model) ScrollDown(n int) {
	if n <= 0 {
		return
	}
	m.bind()
	m.rows.ScrollDown(n, m.selected)
	m.dirty()
}

// ViewportAtTop reports whether the viewport is scrolled to the very top.
func (m *Model) ViewportAtTop() bool {
	return m.rows.Offset() == 0 && len(m.summaries) > 0
}

// ClickAt selects the thread card whose visual row contains rowY, where
// rowY is the panel-local Y coordinate inside the bordered messages-pane
// content area (i.e. paneY as returned by App.panelAt: top border already
// stripped). Returns true when a card was selected and the caller should
// follow up with the open-thread command; false for clicks on the
// "Threads list unavailable" banner row, on inter-card separator rows,
// on the blank-fill region past the last card, and for negative rowY.
//
// Once View has drawn the list, positions come from cards: a wrapped
// preview makes that card taller than cardContentLines, and card i starts
// at cards.starts[i]. Before the first View every preview is treated as
// one line, so cardStride still describes the list. When
// subscriptionsAvailable=false, View prepends a single banner row above
// the body, so rowY=0 is the banner and the body starts at rowY=1.
// yOffset is added to rowY (after banner adjustment) to map from viewport
// coordinates to absolute line index.
func (m *Model) ClickAt(rowY int) bool {
	if rowY < 0 || len(m.summaries) == 0 {
		return false
	}
	bodyY := rowY
	if !m.subscriptionsAvailable {
		if bodyY == 0 {
			return false // banner row
		}
		bodyY--
	}
	m.bind()
	idx, hit := m.rows.ClickAt(bodyY)
	if !hit {
		return false
	}
	if m.selected != idx {
		m.selected = idx
		m.dirty()
	}
	return true
}

// MarkSelectedRead clears the local Unread flag on the currently selected
// summary, if any. Returns true when a flag was actually flipped (so callers
// can refresh dependent state, e.g. the sidebar's threads-row badge). This
// is a presentation-only update: it does not touch Slack server state and
// does not advance the thread_subscriptions row's last_read. The next
// refresh from cache.ListSubscribedThreads will recompute Unread from the
// persisted per-thread LastRead; a subsequent thread_marked WS echo (or
// an explicit MarkThreadRead call) is what durably clears it.
func (m *Model) MarkSelectedRead() bool {
	if m.selected < 0 || m.selected >= len(m.summaries) {
		return false
	}
	if !m.summaries[m.selected].Unread {
		return false
	}
	m.summaries[m.selected].Unread = false
	m.dirty()
	return true
}

// MarkByThreadTSUnread sets the local Unread flag on the summary matching
// (channelID, threadTS) to true. Returns true when a flag was actually
// flipped (i.e., the row existed and was previously read). Like
// MarkByThreadTSReadAt this is presentation-only: it does not touch Slack
// server state. Used by the U-key mark-unread flow and by the inbound
// thread_marked WS handler.
//
// Note: the next refresh from cache.ListSubscribedThreads recomputes
// Unread from the thread_subscriptions row's per-thread LastRead. If
// that value is still ahead of LastReplyTS (e.g. because a stale
// thread_marked persisted it), the flag may flip back to read on
// refresh.
func (m *Model) MarkByThreadTSUnread(channelID, threadTS string) bool {
	if channelID == "" || threadTS == "" {
		return false
	}
	for i := range m.summaries {
		if m.summaries[i].ChannelID == channelID && m.summaries[i].ThreadTS == threadTS {
			if m.summaries[i].Unread {
				return false
			}
			m.summaries[i].Unread = true
			m.dirty()
			return true
		}
	}
	return false
}

// MarkByThreadTSReadAt sets the Unread flag on the summary matching
// (channelID, threadTS) by comparing the thread's read cursor against
// its newest known reply: unread iff LastReplyTS > lastRead. Returns
// true only when the flag actually changed, so callers can skip the
// sidebar badge refresh.
//
// This is the correct handler for an inbound thread_marked echo, which
// carries a cursor. Slack's subscription `active` flag means
// "subscribed", not "unread", and must never be used for this decision.
// Presentation-only: the next cache.ListSubscribedThreads refresh
// recomputes Unread from the same rule against durable state.
func (m *Model) MarkByThreadTSReadAt(channelID, threadTS, lastRead string) bool {
	if channelID == "" || threadTS == "" {
		return false
	}
	for i := range m.summaries {
		if m.summaries[i].ChannelID != channelID || m.summaries[i].ThreadTS != threadTS {
			continue
		}
		want := m.summaries[i].LastReplyTS > lastRead
		if m.summaries[i].Unread == want {
			return false
		}
		m.summaries[i].Unread = want
		m.dirty()
		return true
	}
	return false
}

// UnreadCount returns the number of summaries currently flagged as unread.
func (m *Model) UnreadCount() int {
	n := 0
	for _, s := range m.summaries {
		if s.Unread {
			n++
		}
	}
	return n
}

func (m *Model) clampSelection() {
	if m.selected < 0 {
		m.selected = 0
	}
	if n := len(m.summaries); n == 0 {
		m.selected = 0
	} else if m.selected >= n {
		m.selected = n - 1
	}
}

// View renders the threads list to a string of `height` lines, each
// `width` columns wide. Argument order matches sidebar.View and
// thread.View (height first).
func (m *Model) View(height, width int) string {
	if width < 1 {
		width = 1
	}
	if height < 1 {
		height = 1
	}
	// Reserve one line for the banner when subscriptions are
	// unavailable. The banner is muted-style, truncated to width if
	// needed.
	var bannerLine string
	bodyHeight := height
	if !m.subscriptionsAvailable {
		bannerText := "Threads list unavailable — Slack subscription state could not be fetched. slk will retry on the next reconnect."
		if w := lipgloss.Width(bannerText); w > width {
			// Truncate to width.
			runes := []rune(bannerText)
			for i := range runes {
				if lipgloss.Width(string(runes[:i+1])) > width {
					bannerText = string(runes[:i])
					break
				}
			}
		}
		bannerLine = mutedStyle().Render(bannerText)
		// Pad to full width so the next line starts cleanly.
		if pad := width - lipgloss.Width(bannerLine); pad > 0 {
			bannerLine += strings.Repeat(" ", pad)
		}
		bodyHeight = height - 1
		if bodyHeight < 0 {
			bodyHeight = 0
		}
	}

	// Body: the empty-state placeholder or the rendered rows. Mirror
	// the existing logic but render into bodyHeight, then prepend the
	// banner.
	var body string
	if len(m.summaries) == 0 {
		empty := mutedStyle().Render("no threads")
		body = lipgloss.Place(width, bodyHeight, lipgloss.Center, lipgloss.Center, empty)
	} else {
		// The shared card list renders only the cards in the viewport.
		// The list can hold ~1000 threads.
		m.bind()
		body = m.rows.View(bodyHeight, width, m.selected, m.focused)
	}

	if bannerLine == "" {
		return body
	}
	if bodyHeight == 0 {
		return bannerLine
	}
	return bannerLine + "\n" + body
}

// bind points the shared card list at the current summaries.
func (m *Model) bind() {
	m.rows.SetSource(len(m.summaries), true, m.item, m.headerLine, m.footerLine)
	m.rows.Note(m.sumGen, m.layoutGen)
}

func (m *Model) item(i int) cardlist.Item {
	s := m.summaries[i]
	return cardlist.Item{
		Key:       s.ChannelID + "\x00" + s.ThreadTS,
		Body:      m.styledBody(s),
		HasFooter: true,
	}
}

func (m *Model) headerLine(i, _ int, selected bool) string {
	s := m.summaries[i]
	glyph := channelGlyph(s.ChannelType)
	author := m.resolveUser(s.ParentUserID)
	relTime := formatRelTime(s.ParentTS)
	header := glyph + channelNameStyle().Render(s.ChannelName) + "  " + mutedStyle().Render("·") + "  " + author + "  " + mutedStyle().Render("· "+relTime)
	if s.Unread {
		header += "  " + unreadDotStyle().Render("●")
	}
	return header
}

func (m *Model) footerLine(i, _ int, _ bool) string {
	s := m.summaries[i]
	replyWord := "replies"
	if s.ReplyCount == 1 {
		replyWord = "reply"
	}
	lastBy := m.resolveUser(s.LastReplyBy)
	return "  " + strconv.Itoa(s.ReplyCount) + " " + replyWord + " · last by " + lastBy + " " + formatRelTime(s.LastReplyTS)
}

// styledBody is the parent text rendered as mrkdwn, before wrapping.
// A reply does not change it, so the card list reuses the wrapped lines.
func (m *Model) styledBody(s core.ThreadSummary) string {
	if m.measured == nil {
		m.measured = make(map[previewID]measuredPreview)
	}
	id := previewID{s.ChannelID, s.ThreadTS}
	theme := styles.Version()
	if e, ok := m.measured[id]; ok && e.text == s.ParentText && e.names == m.layoutGen && e.theme == theme {
		return e.body
	}
	var body string
	if s.ParentText == "" && s.ParentUserID == "" {
		body = mutedStyle().Render("(parent not loaded)")
	} else {
		body = messages.RenderSlackMarkdownWith(s.ParentText, messages.RenderSlackMarkdownOpts{
			UserNames:    m.userNames,
			ChannelNames: m.channelNames,
			UserGroups:   m.userGroups,
		})
	}
	m.measured[id] = measuredPreview{text: s.ParentText, names: m.layoutGen, theme: theme, body: body}
	return body
}

// renderCard draws one thread card through the shared painter.
func (m *Model) renderCard(s core.ThreadSummary, width int, selected bool) []string {
	// Find the summary so header/footer closures are not required.
	header := channelGlyph(s.ChannelType) + channelNameStyle().Render(s.ChannelName) + "  " + mutedStyle().Render("·") + "  " + m.resolveUser(s.ParentUserID) + "  " + mutedStyle().Render("· "+formatRelTime(s.ParentTS))
	if s.Unread {
		header += "  " + unreadDotStyle().Render("●")
	}
	replyWord := "replies"
	if s.ReplyCount == 1 {
		replyWord = "reply"
	}
	footer := "  " + strconv.Itoa(s.ReplyCount) + " " + replyWord + " · last by " + m.resolveUser(s.LastReplyBy) + " " + formatRelTime(s.LastReplyTS)
	return cardlist.Paint(header, m.styledBody(s), footer, width, selected, m.focused)
}

// channelGlyph returns the leading glyph for a channel row, matching the
// sidebar's conventions: "#" for public channels, "◆ " for private channels,
// "● " for DMs and group DMs.
func channelGlyph(channelType string) string {
	switch channelType {
	case "private":
		return lipgloss.NewStyle().Foreground(styles.Warning).Render("◆ ")
	case "dm", "group_dm":
		return lipgloss.NewStyle().Foreground(styles.TextMuted).Render("● ")
	default:
		return "# "
	}
}

// resolveUser maps a Slack user ID to a display label: "me" for the current
// user, the cached display name when known, and the raw ID otherwise.
func (m *Model) resolveUser(uid string) string {
	if uid == "" {
		return ""
	}
	if uid == m.selfUserID {
		return "me"
	}
	if name, ok := m.userNames[uid]; ok && name != "" {
		return name
	}
	return uid
}

// formatRelTime parses a Slack-style "1700000000.000000" timestamp and
// returns a coarse "Nm ago" / "Nh ago" / "Nd ago" string. Empty / unparseable
// inputs return "".
func formatRelTime(ts string) string { return cardlist.RelTimeTS(ts) }
