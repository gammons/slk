// Package activityview is the UI model for the "Activity" panel: a vertical
// list of items the user was notified about — @mentions, thread replies,
// reactions to their messages, and DMs — sourced from core.ActivityItem.
//
// It mirrors internal/ui/threadsview so the App layer can wire it
// symmetrically: callers push a fresh page via SetItems and read
// SelectedItem to drive panel switching when the user activates a row.
//
// Each item renders as a two-line card: line 1 is author + activity context
// ("Mention/Thread/Reacted in #ch", or "DM") + relative time; line 2 is the
// hydrated message-body preview (empty until the messages.list hydration
// lands — see SetBodies).
package activityview

import (
	"io"
	"maps"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ui/cardlist"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/styles"
)

// Each activity row is a two-line card (line 1: author + context + time;
// line 2: the hydrated message-body preview) followed by one blank
// separator line, except the last card. card i therefore starts at flat
// line i*cardStride. Same layout and math as threadsview.
const (
	cardContentLines = 2
	cardStride       = cardContentLines + 1
)

// reminderHint fills line 2 of a Slack reminder's card: the feed carries
// no reminder text.
const reminderHint = "Open Slack to see this reminder"

// Local styles, kept package-private and built from the shared color tokens
// so theme changes propagate via styles.Apply().
func mutedStyle() lipgloss.Style {
	return lipgloss.NewStyle().Foreground(styles.TextMuted)
}

func bodyStyle() lipgloss.Style {
	return lipgloss.NewStyle().Foreground(styles.TextPrimary)
}

func unreadDotStyle() lipgloss.Style {
	return lipgloss.NewStyle().Foreground(styles.Primary).Bold(true)
}

// channelNameStyle themes the channel name so it stays readable on light
// themes, mirroring the sidebar's "channel link" convention.
func channelNameStyle() lipgloss.Style {
	return lipgloss.NewStyle().Foreground(styles.Primary).Bold(true)
}

// thickLeftBorder mirrors the messages/threadsview convention: a 1-column
// left border using "▌" that marks the selected row.
var thickLeftBorder = lipgloss.Border{Left: "▌"}

func borderInvisStyle() lipgloss.Style {
	return lipgloss.NewStyle().
		BorderStyle(styles.InvisibleLeftBorder()).BorderLeft(true).
		BorderForeground(styles.Background).
		BorderBackground(styles.Background)
}

func borderSelectStyle(focused bool) lipgloss.Style {
	return lipgloss.NewStyle().
		BorderStyle(thickLeftBorder).BorderLeft(true).
		BorderForeground(styles.SelectionBorderColor(focused)).
		BorderBackground(styles.SelectionTintColor(focused)).
		Background(styles.SelectionTintColor(focused))
}

func borderFillStyle() lipgloss.Style {
	return lipgloss.NewStyle().Background(styles.Background)
}

// Model holds the activity-list state.
type Model struct {
	items        []core.ActivityItem
	userNames    map[string]string
	channelNames map[string]string
	channelTypes map[string]string
	selfUserID   string
	emoji        messages.EmojiContext
	flushes      []func(io.Writer) error

	// bodies holds hydrated message text/author for each item ref,
	// keyed by core.ActivityMsgKey(channelID, ts). Filled by SetBodies
	// after the messages.list second fetch; a row renders ref-only until
	// its body arrives.
	bodies map[string]core.ActivityMessage

	// unreadOnly tracks the read/unread filter flag. The view only tracks
	// it and shows an indicator; the App re-fetches with unread_only=true
	// when it flips (the server does the filtering).
	unreadOnly bool

	selected int
	yOffset  int
	focused  bool

	// snappedSelection lets View() avoid snapping yOffset back to the
	// selected row on every render (see threadsview for the rationale).
	snappedSelection int
	hasSnapped       bool

	// linkHits are the OSC 8 links of the card lines last rendered:
	// absolute flat line, display columns and URL. Clicks on a card
	// first ask for a link, then select/open the card.
	linkHits []activityLinkHit

	version int64
}

// activityLinkHit is one link's footprint in the Activity list's flat
// line coordinates (the row the click math already uses).
type activityLinkHit struct {
	line             int
	colStart, colEnd int
	url              string
}

// New creates an empty Model. userNames resolves actor IDs to display names;
// selfUserID renders the current user as "me".
func New(userNames map[string]string, selfUserID string) Model {
	if userNames == nil {
		userNames = map[string]string{}
	}
	return Model{
		userNames:    userNames,
		selfUserID:   selfUserID,
		channelNames: map[string]string{},
		channelTypes: map[string]string{},
		bodies:       map[string]core.ActivityMessage{},
	}
}

// SetBodies installs hydrated message bodies (keyed by
// core.ActivityMsgKey) fetched via messages.list, and forces a re-render.
// Identical contents are a no-op: every feed load re-hydrates, usually to
// the same bodies.
func (m *Model) SetBodies(bodies map[string]core.ActivityMessage) {
	if bodies == nil {
		bodies = map[string]core.ActivityMessage{}
	}
	if maps.Equal(m.bodies, bodies) {
		return
	}
	m.bodies = bodies
	m.dirty()
}

// Version returns a counter that increments any time View() output could
// change. App's panel-output cache uses this to reuse rendered frames.
func (m *Model) Version() int64 { return m.version }

func (m *Model) dirty() { m.version++ }

// SetUserNames replaces the user id -> display name map. No-op (no version
// bump) when the new map is content-equal to the current one so the
// App-level panel cache can hit on idle re-renders.
func (m *Model) SetUserNames(names map[string]string) {
	if names == nil {
		names = map[string]string{}
	}
	if stringMapsEqual(m.userNames, names) {
		return
	}
	m.userNames = names
	m.dirty()
}

// SetEmojiContext gives the cards the workspace's custom emoji map and
// image placement context, so a body shortcode renders as the same
// glyph or image it does in the message pane. The image fetches land
// later and are collected as EmojiFlushes for the App to upload.
func (m *Model) SetEmojiContext(ctx messages.EmojiContext) {
	m.emoji = ctx
	m.flushes = nil
	m.dirty()
}

// SetEmojiCustoms updates only the workspace custom emoji map, the same
// partial update the panes take when emoji.list lands after the initial
// context.
func (m *Model) SetEmojiCustoms(customs map[string]string) {
	m.emoji.Customs = customs
	m.dirty()
}

// HandleEmojiImageReady invalidates the rendered cards when an emoji
// image fetch settles, so the next View places the warm image. The
// emoji context itself is unchanged: replacing it with the App's saved
// context here would drop the workspace customs map that arrived after
// that context was captured.
func (m *Model) HandleEmojiImageReady(string) { m.dirty() }

// Flushes returns the kitty uploads for the images the last View
// placed. The App writes them, like the message pane's flushes.
func (m *Model) Flushes() []func(io.Writer) error { return m.flushes }

// PatchUserName records a display name resolved after SetUserNames and
// bumps the version when a card shows that user (as actor, hydrated
// author, or a <@id> mention in the body). The map is normally the App's
// shared one, which already holds the name, so the bump is decided by
// the cards rather than by a map change; unrelated names, which resolve
// in bursts, cost no re-render.
func (m *Model) PatchUserName(userID, displayName string) {
	if userID == "" {
		return
	}
	if m.userNames == nil {
		m.userNames = map[string]string{}
	}
	m.userNames[userID] = displayName
	mention := "<@" + userID
	for _, it := range m.items {
		body := m.bodies[core.ActivityMsgKey(it.ChannelID, it.TS)]
		if it.AuthorID == userID || body.UserID == userID || strings.Contains(body.Text, mention) {
			m.dirty()
			return
		}
	}
}

// SetChannelNames replaces the channel id -> name map. No-op when
// content-equal to the current one.
func (m *Model) SetChannelNames(names map[string]string) {
	if names == nil {
		names = map[string]string{}
	}
	if stringMapsEqual(m.channelNames, names) {
		return
	}
	m.channelNames = names
	m.dirty()
}

// SetChannelTypes replaces the channel id -> type map ("channel",
// "private", "dm", "group_dm"), which decides how a conversation is named
// on a card. No-op when content-equal to the current one.
func (m *Model) SetChannelTypes(types map[string]string) {
	if types == nil {
		types = map[string]string{}
	}
	if stringMapsEqual(m.channelTypes, types) {
		return
	}
	m.channelTypes = types
	m.dirty()
}

// stringMapsEqual reports whether two map[string]string have identical
// contents. Hand-rolled (rather than reflect.DeepEqual) because it runs on
// the render hot path.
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

// SetSelfUserID updates the current user's ID. Used to render "me" labels.
func (m *Model) SetSelfUserID(id string) {
	if m.selfUserID != id {
		m.selfUserID = id
		m.dirty()
	}
}

// SetFocused marks whether the panel currently has keyboard focus.
func (m *Model) SetFocused(f bool) {
	if m.focused != f {
		m.focused = f
		m.dirty()
	}
}

// Focused reports whether the panel currently has keyboard focus.
func (m *Model) Focused() bool { return m.focused }

// UnreadOnly reports whether the unread-only filter is currently on.
func (m *Model) UnreadOnly() bool { return m.unreadOnly }

// ToggleUnreadOnly flips the unread-only filter flag and returns its new
// value. The App observes the returned value and re-fetches the feed with
// unread_only set accordingly; the view merely tracks the flag.
func (m *Model) ToggleUnreadOnly() bool {
	m.unreadOnly = !m.unreadOnly
	m.dirty()
	return m.unreadOnly
}

// SetItems replaces the list of activity items. If the previously-selected
// item (by Key) is still present, the selection follows it to its new
// position; otherwise the cursor stays where it is, on whatever took the
// item's place, as when a reload drops the item just read.
//
// Identical contents are a no-op (no version bump, no re-snap): every
// activation of the view refetches the feed, usually unchanged.
func (m *Model) SetItems(items []core.ActivityItem) {
	if slices.Equal(m.items, items) {
		return
	}
	prevKey, hadSel := m.selectedKey()
	m.items = items

	newSel := m.selected
	if hadSel {
		for i, it := range items {
			if it.Key == prevKey {
				newSel = i
				break
			}
		}
	}
	m.selected = newSel
	m.clampSelection()
	m.hasSnapped = false // force re-snap on next render
	m.dirty()
}

// Items returns the current list of activity items.
func (m *Model) Items() []core.ActivityItem { return m.items }

// SelectedIndex returns the selection cursor's position, or 0 when empty.
func (m *Model) SelectedIndex() int { return m.selected }

// SelectedItem returns the currently selected ActivityItem (ChannelID / TS /
// ThreadTS carry enough to open the target), with ok=false when the list is
// empty.
func (m *Model) SelectedItem() (core.ActivityItem, bool) {
	if len(m.items) == 0 || m.selected < 0 || m.selected >= len(m.items) {
		return core.ActivityItem{}, false
	}
	return m.items[m.selected], true
}

// selectedKey returns the Key of the currently selected item, with ok=false
// when empty. Used by SetItems to re-anchor selection across refreshes.
func (m *Model) selectedKey() (string, bool) {
	it, ok := m.SelectedItem()
	if !ok {
		return "", false
	}
	return it.Key, true
}

// MoveDown advances the cursor by one row, clamping at the bottom.
func (m *Model) MoveDown() {
	if m.selected < len(m.items)-1 {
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
	if n := len(m.items); n > 0 && m.selected != n-1 {
		m.selected = n - 1
		m.dirty()
	}
}

// ScrollUp moves the viewport up n lines without changing the selection.
func (m *Model) ScrollUp(n int) {
	if n <= 0 {
		return
	}
	m.yOffset -= n
	if m.yOffset < 0 {
		m.yOffset = 0
	}
	m.snappedSelection = m.selected
	m.hasSnapped = true
	m.dirty()
}

// ScrollDown moves the viewport down n lines without changing the selection.
// View() clamps yOffset against the actual content height.
func (m *Model) ScrollDown(n int) {
	if n <= 0 {
		return
	}
	m.yOffset += n
	m.snappedSelection = m.selected
	m.hasSnapped = true
	m.dirty()
}

// ViewportAtTop reports whether the viewport is scrolled to the very top.
func (m *Model) ViewportAtTop() bool {
	return m.yOffset == 0 && len(m.items) > 0
}

// ClickAt selects the activity row whose visual row contains rowY (the
// panel-local Y inside the bordered messages-pane content area). Returns
// true when a row was selected and the caller should follow up with the
// open command; false for separator rows, the blank-fill region past the
// last row, and negative rowY. A click on either line of a card maps to
// the same item via absLine / cardStride.
func (m *Model) ClickAt(rowY int) bool {
	if rowY < 0 {
		return false
	}
	absLine := m.yOffset + rowY
	if absLine%cardStride >= cardContentLines {
		return false
	}
	idx := absLine / cardStride
	if idx < 0 || idx >= len(m.items) {
		return false
	}
	if m.selected != idx {
		m.selected = idx
		m.dirty()
	}
	return true
}

// HitTestLink returns the URL of the hyperlink at (rowY, col) in the
// last View's coordinates. The column is display-based, matching the
// frame's cells.
func (m *Model) HitTestLink(rowY, col int) (string, bool) {
	if rowY < 0 {
		return "", false
	}
	absLine := m.yOffset + rowY
	for _, h := range m.linkHits {
		if h.line == absLine && col >= h.colStart && col < h.colEnd {
			return h.url, true
		}
	}
	return "", false
}

// SelectedBody returns the hydrated body of the selected item, when its
// messages.list fetch has landed. The Activity panel's copy and link
// keys use it; the App's content panes cannot, they are showing another
// conversation behind this view.
func (m *Model) SelectedBody() (core.ActivityMessage, bool) {
	it, ok := m.SelectedItem()
	if !ok {
		return core.ActivityMessage{}, false
	}
	body, ok := m.bodies[core.ActivityMsgKey(it.ChannelID, it.TS)]
	return body, ok
}

// UnreadCount returns the number of items currently flagged unread.
func (m *Model) UnreadCount() int {
	n := 0
	for _, it := range m.items {
		if it.IsUnread {
			n++
		}
	}
	return n
}

// SetItemRead sets the read state of the item with the given key and
// reports whether there was one: the list may have been refetched since
// the caller took the item. The item stays in the list either way; with
// the unread-only filter on, it goes on the next fetch.
func (m *Model) SetItemRead(key string, read bool) bool {
	for i := range m.items {
		if m.items[i].Key != key {
			continue
		}
		if m.items[i].IsUnread == read {
			m.items[i].IsUnread = !read
			m.dirty()
		}
		return true
	}
	return false
}

// RemoveItem takes the item with the given key off the list, if it is
// there. The selection stays where it was, on the item that followed.
func (m *Model) RemoveItem(key string) {
	i := slices.IndexFunc(m.items, func(it core.ActivityItem) bool { return it.Key == key })
	if i < 0 {
		return
	}
	// A new slice: the caller of SetItems still holds the old one.
	m.items = slices.Concat(m.items[:i], m.items[i+1:])
	if m.selected > i {
		m.selected--
	}
	m.clampSelection()
	m.dirty()
}

// RestoreItem puts back an item RemoveItem took, at its place in the
// newest-first order, unless a reload already has. The cursor stays on the
// item it is on.
func (m *Model) RestoreItem(it core.ActivityItem) {
	if slices.ContainsFunc(m.items, func(have core.ActivityItem) bool { return have.Key == it.Key }) {
		return
	}
	i := slices.IndexFunc(m.items, func(have core.ActivityItem) bool { return have.FeedTS < it.FeedTS })
	if i < 0 {
		i = len(m.items)
	}
	if i <= m.selected && len(m.items) > 0 {
		m.selected++
	}
	m.items = slices.Concat(m.items[:i], []core.ActivityItem{it}, m.items[i:])
	m.dirty()
}

func (m *Model) clampSelection() {
	if m.selected < 0 {
		m.selected = 0
	}
	if n := len(m.items); n == 0 {
		m.selected = 0
	} else if m.selected >= n {
		m.selected = n - 1
	}
}

// View renders the activity list to `height` lines, each `width` columns
// wide. Argument order matches sidebar.View / thread.View (height first).
func (m *Model) View(height, width int) string {
	// Link footprints are per frame: only what this View draws can be
	// clicked. Clear before the empty-list return too, or a refresh that
	// empties the feed leaves the previous cards' links live.
	m.linkHits = m.linkHits[:0]
	m.flushes = m.flushes[:0]
	if width < 1 {
		width = 1
	}
	if height < 1 {
		height = 1
	}

	if len(m.items) == 0 {
		msg := "no activity"
		if m.unreadOnly {
			msg = "no unread activity"
		}
		empty := mutedStyle().Render(msg)
		return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, empty)
	}

	// Cards have a fixed stride, so the scroll math needs only the line
	// count; render just the cards in the viewport.
	totalLines := len(m.items)*cardStride - 1
	if !m.hasSnapped || m.snappedSelection != m.selected {
		m.snapToSelected(height, totalLines)
		m.snappedSelection = m.selected
		m.hasSnapped = true
	}
	maxOffset := totalLines - height
	if maxOffset < 0 {
		maxOffset = 0
	}
	if m.yOffset > maxOffset {
		m.yOffset = maxOffset
	}
	if m.yOffset < 0 {
		m.yOffset = 0
	}
	end := m.yOffset + height
	if end > totalLines {
		end = totalLines
	}
	visible := m.renderLines(m.yOffset, end, width)
	if pad := height - len(visible); pad > 0 {
		filler := blankLine(width)
		out := make([]string, 0, height)
		out = append(out, visible...)
		for i := 0; i < pad; i++ {
			out = append(out, filler)
		}
		visible = out
	}
	return strings.Join(visible, "\n")
}

// snapToSelected adjusts yOffset so the selected card's content lines are
// fully inside the viewport.
func (m *Model) snapToSelected(height, totalLines int) {
	start := m.selected * cardStride
	end := start + cardContentLines

	if end > m.yOffset+height {
		m.yOffset = end - height
	}
	if start < m.yOffset {
		m.yOffset = start
	}
	if m.yOffset < 0 {
		m.yOffset = 0
	}
	maxOffset := totalLines - height
	if maxOffset < 0 {
		maxOffset = 0
	}
	if m.yOffset > maxOffset {
		m.yOffset = maxOffset
	}
}

// renderLines returns lines [start, end) of the flat line list -- each
// item's two-line card, with a blank separator between adjacent cards, so
// the windowing / snap / click math stays stride-based -- rendering only
// the cards that overlap that range.
func (m *Model) renderLines(start, end, width int) []string {
	if end <= start {
		return nil
	}
	out := make([]string, 0, end-start)
	var separator string
	for i := start / cardStride; i < len(m.items) && i*cardStride < end; i++ {
		base := i * cardStride
		l1, l2 := m.renderCard(m.items[i], width, i == m.selected)
		for j, line := range [cardContentLines]string{l1, l2} {
			if abs := base + j; abs >= start && abs < end {
				out = append(out, line)
				for _, sp := range messages.ScanOsc8Spans([]string{line}) {
					m.linkHits = append(m.linkHits, activityLinkHit{
						line: abs, colStart: sp.ColStart, colEnd: sp.ColEnd, url: sp.URL,
					})
				}
			}
		}
		if sep := base + cardContentLines; i < len(m.items)-1 && sep >= start && sep < end {
			if separator == "" {
				separator = blankLine(width)
			}
			out = append(out, separator)
		}
	}
	return out
}

// blankLine returns an exactly `width`-column-wide empty line.
func blankLine(width int) string {
	return lipgloss.NewStyle().Width(width).Render("")
}

// renderCard returns the two lines for one activity item:
//
//	<glyph> <author>  <Verb> in #<channel>              <relTime> [●]
//	  <body preview>            (reactions prefix the :emoji:)
//
// Line 1 is author-first with a natural-language context ("Mention in
// #x" / "Thread in #x" / "Reacted in #x" / "DM"), mirroring the desktop
// Activity feed; line 2 is the hydrated message body (empty until the
// messages.list fetch lands). Selection is a green left border (▌) on
// both lines; unread items get a trailing dot on line 1.
func (m *Model) renderCard(it core.ActivityItem, width int, selected bool) (string, string) {
	contentWidth := width - 1
	if contentWidth < 1 {
		contentWidth = 1
	}

	body := m.bodies[core.ActivityMsgKey(it.ChannelID, it.TS)]

	// Author = the actor (reactor for reactions, message author
	// otherwise), falling back to the hydrated message's user when the
	// ref carried no author (thread_v2 / dm).
	authorID := it.AuthorID
	if authorID == "" {
		authorID = body.UserID
	}
	author := m.resolveUser(authorID)
	// A DM row is about the conversation, so it is headed by the other
	// person (the DM's name) rather than by whoever wrote last, which is
	// often you.
	if isDMItem(it.Type) {
		if name := m.channelNames[it.ChannelID]; name != "" {
			author = name
		}
	}

	left := activityGlyph(it.Type) + " "
	if author != "" {
		left += authorStyle().Render(author)
	}
	if ctx := m.contextLabel(it); ctx != "" {
		if author != "" {
			left += "  "
		}
		left += ctx
	}
	right := ""
	if rel := formatRelTime(it.FeedTS); rel != "" {
		right = mutedStyle().Render(rel)
	}
	if it.IsUnread {
		if right != "" {
			right += " "
		}
		right += unreadDotStyle().Render("●")
	}
	line1 := layoutLine(left, right, contentWidth)

	// Render the body the way the Threads view and message pane do, then
	// fold it onto one line: a card has exactly cardContentLines lines,
	// so a newline in the message would desync the windowing/click math.
	opts := messages.RenderSlackMarkdownOpts{
		UserNames:    m.userNames,
		ChannelNames: m.channelNames,
		PlaceCtx:     m.emoji.PlaceCtx,
		EmojiCells:   m.emoji.Cells,
		Customs:      m.emoji.Customs,
		EmojiFlushes: &m.flushes,
	}
	preview := ""
	if body.Text != "" {
		preview = messages.RenderSlackMarkdownWith(body.Text, opts)
	}
	if detail := activityDetail(it); detail != "" {
		detail = messages.RenderSlackMarkdownWith(detail, opts)
		if preview != "" {
			preview = detail + "  " + preview
		} else {
			preview = detail
		}
	}
	// The renderer leaves plain text unstyled, so set the base text colour
	// here (the message pane does the same via styles.MessageText). Only
	// the foreground: a background would paint over the selection tint.
	if it.Type == "saved_reminder" && preview == "" {
		preview = mutedStyle().Render(reminderHint)
	}
	preview = strings.ReplaceAll(preview, "\n", " ")
	if selected {
		// The renderer restores the theme background after each styled
		// span; on the selected card that must be the selection tint.
		preview = messages.RepaintBgToSelectionTint(preview, m.focused)
	}
	line2 := "  "
	if isDMItem(it.Type) && preview != "" && m.selfUserID != "" && body.UserID == m.selfUserID {
		// Outside bodyStyle: its closing reset would drop the body's
		// text colour.
		line2 += mutedStyle().Render("You: ")
	}
	line2 += bodyStyle().Render(preview)

	return m.wrapLine(line1, contentWidth, selected), m.wrapLine(line2, contentWidth, selected)
}

// contextLabel renders the natural-language activity context for line 1:
// "Mention in #ch" / "Thread in #ch" / "Reacted in #ch" / "DM" (no channel
// for DMs). An unrecognised type is labelled with the type itself; see
// fallbackVerb.
func (m *Model) contextLabel(it core.ActivityItem) string {
	verb := contextVerb(it.Type)
	if verb == "" {
		verb = fallbackVerb(it.Type)
	}
	if isDMItem(it.Type) {
		return mutedStyle().Render(verb)
	}
	ch := m.resolveChannel(it.ChannelID)
	if ch == "" {
		return mutedStyle().Render(verb)
	}
	switch chType := m.channelTypes[it.ChannelID]; chType {
	case "dm":
		// The other person is already on the card as the author.
		return mutedStyle().Render(verb + " in DM")
	case "private", "group_dm":
		return mutedStyle().Render(verb+" in ") + channelNameStyle().Render(messages.ChannelGlyph(chType)+" "+ch)
	default:
		return mutedStyle().Render(verb+" in ") + channelNameStyle().Render("#"+ch)
	}
}

// isDMItem reports whether an activity type is a DM row, which is headed
// by the conversation rather than by the latest message's sender.
func isDMItem(itemType string) bool {
	return itemType == "dm" || itemType == "bot_dm_bundle"
}

// contextVerb maps an item type to its Activity-feed verb.
func contextVerb(itemType string) string {
	switch itemType {
	case "at_user", "at_user_group", "at_channel", "at_everyone",
		"keyword", "list_user_mentioned", "unjoined_channel_mention", "channel":
		return "Mention"
	case "thread_v2":
		return "Thread"
	case "message_reaction":
		return "Reacted"
	case "dm", "bot_dm_bundle":
		return "DM"
	case "saved_reminder":
		return "Reminder"
	default:
		return ""
	}
}

// fallbackVerb labels an item type contextVerb does not know, from the
// type itself ("saved_reminder" -> "Saved reminder"). Such an item may
// carry no message ref, leaving the card no author and no body, so
// without this label it rendered as a blank row (issue #285).
func fallbackVerb(itemType string) string {
	if itemType == "" {
		return "Unknown activity"
	}
	s := strings.ReplaceAll(itemType, "_", " ")
	return strings.ToUpper(s[:1]) + s[1:]
}

// authorStyle renders the actor name in bold so it anchors the card.
func authorStyle() lipgloss.Style {
	return lipgloss.NewStyle().Bold(true)
}

// layoutLine places `right` flush against the right edge of a width-column
// line with `left` on the left, padding between. When there's no room for
// both, the right meta is dropped and the left is clipped. Widths are
// measured with lipgloss so ANSI styling doesn't skew the math.
func layoutLine(left, right string, width int) string {
	if right == "" {
		return clipToWidth(left, width)
	}
	lw := lipgloss.Width(left)
	rw := lipgloss.Width(right)
	if lw+1+rw > width {
		return clipToWidth(left, width)
	}
	return left + strings.Repeat(" ", width-lw-rw) + right
}

// wrapLine clips a rendered line to contentWidth and applies the selection
// border + background fill (shared by both card lines so selection spans
// the whole card).
func (m *Model) wrapLine(line string, contentWidth int, selected bool) string {
	line = clipToWidth(line, contentWidth)
	// Each styled span ends in a reset that drops the row's background;
	// restore it so the row is filled edge to edge.
	bg := messages.BgANSI()
	if selected {
		bg = messages.SelectionTintBgANSI(m.focused)
	}
	line = messages.ReapplyBgAfterResets(line, bg)
	borderStyle := borderInvisStyle()
	fill := borderFillStyle().Width(contentWidth)
	if selected {
		borderStyle = borderSelectStyle(m.focused)
		fill = lipgloss.NewStyle().
			Background(styles.SelectionTintColor(m.focused)).
			Width(contentWidth)
	}
	return borderStyle.Render(fill.Render(line))
}

// activityGlyph returns the leading glyph for a row keyed on the item type:
// "@" for mentions, the sidebar's thread flag for thread replies, a star
// for reactions, the sidebar's DM dot for DMs, and a clock face for
// reminders. Each is one column wide
// and has no colour-emoji form, so terminals agree on its width. Pure (no
// styling) so it can be unit-tested.
func activityGlyph(itemType string) string {
	switch itemType {
	case "at_user", "at_user_group", "at_channel", "at_everyone",
		"keyword", "list_user_mentioned", "unjoined_channel_mention", "channel":
		return "@"
	case "thread_v2":
		return "⚑"
	case "message_reaction":
		return "✦"
	case "dm", "bot_dm_bundle":
		return "●"
	case "saved_reminder":
		return "◷"
	default:
		return "•"
	}
}

// activityDetail returns a short detail (currently the reaction emoji
// ":name:") that renderCard prefixes to the body preview for
// message_reaction items. Pure so it can be unit-tested.
func activityDetail(it core.ActivityItem) string {
	if it.Type == "message_reaction" && it.Reaction != "" {
		return ":" + it.Reaction + ":"
	}
	return ""
}

// resolveChannel maps a channel ID to its cached name (falling back to the
// raw ID when uncached — acceptable for MVP; a mention can reference a
// channel slk hasn't cached).
func (m *Model) resolveChannel(id string) string {
	if id == "" {
		return ""
	}
	if name, ok := m.channelNames[id]; ok && name != "" {
		return name
	}
	return id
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
// returns a coarse "Nm ago" / "Nh ago" / "Nd ago" string. Empty /
// unparseable inputs return "".
func formatRelTime(ts string) string { return cardlist.RelTimeTS(ts) }

// clipToWidth cuts s to width display columns. ansi.Truncate keeps
// escape sequences (SGR and OSC 8) whole, so a clipped card keeps its
// link styling and hyperlink instead of a half-written sequence.
func clipToWidth(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= width {
		return s
	}
	return ansi.Truncate(s, width, "…")
}
