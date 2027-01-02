// internal/ui/compose/model.go
package compose

import (
	"fmt"
	"image/color"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/gammons/slk/internal/bubbles/channelpicker"
	"github.com/gammons/slk/internal/bubbles/commandpicker"
	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/emoji"
	"github.com/gammons/slk/internal/memcache"
	"github.com/gammons/slk/internal/ui/emojipicker"
	"github.com/gammons/slk/internal/ui/mentionpicker"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/styles"
	"github.com/gammons/slk/internal/ui/vimedit"
	"github.com/gammons/slk/internal/usergroups"
)

// draftKey identifies one conversation's composer slot. It is a
// comparable struct (not a concatenated string) so map lookups don't
// allocate. An empty threadTS is a plain channel/DM draft; an empty
// channelID marks a detached composer with no storage slot.
type draftKey struct {
	teamID    string
	channelID string
	threadTS  string
}

// draft is an inactive conversation's unsent composer state. The
// attachments slice is moved by ownership (no clone) between the
// visible composer and the map entry.
type draft struct {
	text        string
	attachments []core.PendingAttachment
}

// isEmpty reports whether the draft carries nothing worth storing.
func (d draft) isEmpty() bool {
	return d.text == "" && len(d.attachments) == 0
}

type Model struct {
	input       textarea.Model
	channelName string

	// draftInput draws drafts DraftView shows, a textarea of its own so
	// drawing one never moves the input's cursor or scroll. draftViews
	// caches at most draftViewLimit split renders, not the drafts themselves.
	draftInput textarea.Model
	draftViews *memcache.Cache[draftKey, draftViewEntry]
	width      int // display width, set by SetWidth

	// Mention picker state
	mentionPicker   mentionpicker.Model
	mentionActive   bool
	mentionStartCol int // cursor column where @ was typed
	users           []mentionpicker.User
	reverseNames    map[string]string // displayName -> userID
	userGroups      map[string]string // usergroup ID -> handle for active workspace

	// sendEntries caches sendMentions' sorted list; nil means rebuild.
	// mentionGen counts changes to the data it is built from
	// (reverseNames, userGroups, reverseChannels), so a cache of
	// translated text can tell when to translate again. Every write of
	// that data goes through mentionDataChanged.
	sendEntries []sendMention
	mentionGen  uint64

	// activeChannelID drives the mention picker. The membership store pins
	// snapshots for active composers and may be shared by both panes.
	activeChannelID string
	memberships     *MembershipStore

	// drafts stores inactive conversations' unsent composer state,
	// keyed by (team, channel, thread). Only inactive slots hold an
	// entry: the visible composer lives in input/pending, and its key
	// is deleted when restored. Draft ownership does NOT ride on
	// activeChannelID (that field is mention-picker context only).
	activeKey draftKey
	drafts    map[draftKey]draft

	// Channel picker state. Mirrors the mention picker exactly:
	// channelStartCol is the byte offset of the FIRST CHARACTER AFTER
	// the trigger '#' within input.Value() (the '#' itself sits at
	// channelStartCol-1). channels is the available channel set;
	// reverseChannels maps channel-name -> channel-ID for outbound
	// translation in TranslateMentionsForSend.
	channelPicker   channelpicker.Model
	channelActive   bool
	channelStartCol int
	channels        []channelpicker.Channel
	reverseChannels map[string]string // channel name -> channel ID

	// Emoji picker state. emojiStartCol is the byte offset of the FIRST
	// CHARACTER AFTER the trigger ':' within input.Value() (mirrors
	// mentionStartCol semantics; the trigger ':' itself sits at
	// emojiStartCol-1).
	emojiPicker   emojipicker.Model
	emojiActive   bool
	emojiStartCol int

	// Slash-command picker. It opens only when "/" is typed at the
	// start of an empty composer. commandStartCol is the byte offset
	// of the first character after that "/", mirroring channelStartCol.
	commandPicker   commandpicker.Model
	commandActive   bool
	commandStartCol int

	// placeholderOverride, when non-empty, replaces the default
	// "Message #channel..." placeholder. Used by edit mode to display
	// "Editing message — Enter to save, Esc to cancel".
	placeholderOverride string

	// pending lists attachments queued for the next send. Cleared on
	// successful submit; preserved on failure for retry.
	pending []core.PendingAttachment

	// uploading is true while attachments are mid-upload. Causes the
	// chip row to render in muted style and the Update() to refuse
	// Esc / Backspace-clear.
	uploading bool

	// broadcast is Slack's "Also send to #channel" toggle for thread
	// replies: when true, the next send posts the reply to the parent
	// channel feed as well (reply_broadcast=true). Only meaningful for
	// the thread compose; the channel compose never exposes the toggle.
	// Non-sticky: cleared on send / Reset() and when a different thread
	// opens, so a high-visibility broadcast never silently repeats.
	broadcast bool

	// preview is the draft preview's on/off state (ctrl+r), per box and
	// off by default. clearVisibleDraft turns it off, so a send, a
	// cleared box and a move to another conversation all close it;
	// the app also closes it when you leave insert mode.
	// previewText and previewBody cache its two steps (preview.go).
	preview     bool
	previewText previewTextCache
	previewBody previewBodyCache

	// editingExternally is true while Ctrl+E's editor is open. Update()
	// refuses all key input while set.
	editingExternally bool

	// vim is the vi normal-mode engine (compose.vim_mode). Its history
	// belongs to the visible text, so it is reset whenever that text is
	// replaced wholesale (send, draft swap, SetValue).
	vim vimedit.Editor

	// spelling underlines misspelled words (compose.spellcheck); nil is
	// off.
	spelling *spelling

	// version increments on every Update / state mutation. Used by App's
	// panel-cache layer so the wrapped compose panel only re-renders when
	// the compose has actually changed.
	version int64
}

// Version returns the render version. Increments on Update and any state
// mutation that alters View() output.
func (m *Model) Version() int64 { return m.version }

func (m *Model) dirty() { m.version++ }

// defaultPlaceholder returns the default channel-aware placeholder text.
func (m *Model) defaultPlaceholder() string {
	return placeholderFor(m.channelName)
}

func placeholderFor(channelName string) string {
	return "Message #" + channelName + "... (i to insert)"
}

// effectivePlaceholder returns the override if set, else the default.
func (m *Model) effectivePlaceholder() string {
	if m.placeholderOverride != "" {
		return m.placeholderOverride
	}
	return m.defaultPlaceholder()
}

func New(channelName string) Model {
	return NewWithMembership(channelName, &MembershipStore{})
}

// NewWithMembership constructs a composer that shares membership snapshots
// with the other composers using the same store.
func NewWithMembership(channelName string, memberships *MembershipStore) Model {
	m := Model{
		input:       newInput(placeholderFor(channelName)),
		draftInput:  newInput(""),
		channelName: channelName,
		drafts:      make(map[draftKey]draft),
		memberships: memberships,
		channelPicker: channelpicker.New(
			channelpicker.WithStyles(channelPickerStyles())),
		commandPicker: commandpicker.New(nil,
			commandpicker.WithStyles(commandPickerStyles())),
	}

	// The draft textarea's height is set from the draft it draws, capped
	// like autoGrow caps the input's.
	m.draftInput.DynamicHeight = false
	setTextareaColors(&m.draftInput, styles.SurfaceDark, styles.TextMuted)
	return m
}

func newInput(placeholder string) textarea.Model {
	ta := textarea.New()
	ta.Placeholder = placeholder
	ta.CharLimit = 40000
	// MaxHeight is the textarea's logical-line cap, which also gates
	// InsertNewline via atContentLimit(). We want users to be able to
	// compose arbitrarily long multi-line drafts (Slack itself imposes
	// no line cap below the 40k char limit), so we set this high. The
	// *visible* row cap is enforced separately in autoGrow() via
	// composeMaxVisibleRows so the box still scrolls internally instead
	// of pushing the rest of the UI off-screen.
	ta.MaxHeight = 1000
	// DynamicHeight delegates height-tracking to the textarea itself,
	// which calls recalculateHeight() after every input mutation
	// (insert / delete / paste / SetValue). Without it, the textarea
	// keeps its initial height of 1 forever and a soft-wrapped long
	// line is invisibly scrolled inside a single-row viewport. Our
	// autoGrow() also adjusts height, but only fires from compose's
	// Update path; SetValue (used by emoji/mention insertion) bypassed
	// it and could leave the textarea visually stuck at 1 row.
	ta.DynamicHeight = true
	ta.MinHeight = 1
	ta.SetHeight(1)
	ta.ShowLineNumbers = false
	ta.Prompt = ""
	ta.SetWidth(40)
	setTextareaColors(&ta, styles.SurfaceDark, styles.TextPrimary)
	return ta
}

// RefreshStyles re-applies textarea styles from current theme colors.
// Call after theme changes.
func (m *Model) RefreshStyles() {
	m.setInputBackground(styles.SurfaceDark)
	setTextareaColors(&m.draftInput, styles.SurfaceDark, styles.TextMuted)
	m.ClearDraftViews()
	m.channelPicker.SetStyles(channelPickerStyles())
	m.commandPicker.SetStyles(commandPickerStyles())
	m.dirty()
}

// setInputBackground paints the textarea, including its text and
// placeholder, on bg. View uses it so insert mode can fill the text
// area without storing that color on the model.
func (m *Model) setInputBackground(bg color.Color) {
	setTextareaColors(&m.input, bg, styles.TextPrimary)
}

func setTextareaColors(ta *textarea.Model, bg, fg color.Color) {
	base := lipgloss.NewStyle().Background(bg).Foreground(fg)
	s := ta.Styles()
	s.Focused.Base = base
	s.Focused.Text = base
	s.Focused.CursorLine = base
	s.Focused.EndOfBuffer = base
	s.Focused.Prompt = base
	s.Blurred.Base = base
	s.Blurred.Text = base
	s.Blurred.CursorLine = base
	s.Blurred.EndOfBuffer = base
	s.Blurred.Prompt = base
	s.Focused.Placeholder = base.Foreground(styles.TextMuted)
	s.Blurred.Placeholder = base.Foreground(styles.TextMuted)
	s.Cursor.Color = fg
	ta.SetStyles(s)
}

func (m *Model) SetChannel(name string) {
	if m.channelName != name {
		m.channelName = name
		if m.placeholderOverride == "" {
			m.input.Placeholder = m.defaultPlaceholder()
		}
		m.dirty()
	}
}

// SetPlaceholderOverride sets a custom placeholder string. Pass "" to
// clear the override and restore the default channel-aware placeholder.
//
// The override persists across Blur, SetChannel, and Reset, and is
// hidden while the textarea is focused. Callers entering an "edit
// mode" should set the override on entry and clear it on exit.
func (m *Model) SetPlaceholderOverride(text string) {
	m.placeholderOverride = text
	m.input.Placeholder = m.effectivePlaceholder()
	m.dirty()
}

func (m *Model) Focus() tea.Cmd {
	m.input.Placeholder = "" // hide placeholder when focused
	m.dirty()
	return m.input.Focus()
}

func (m *Model) Blur() {
	m.input.Placeholder = m.effectivePlaceholder()
	m.input.Blur()
	m.dirty()
}

func (m *Model) Value() string {
	return m.input.Value()
}

// Fits reports whether SetValue(s) would keep all of s: the textarea
// silently cuts anything past its CharLimit. Tabs count as the four
// spaces its sanitizer turns them into.
func (m *Model) Fits(s string) bool {
	return utf8.RuneCountInString(s)+3*strings.Count(s, "\t") <= m.input.CharLimit
}

func (m *Model) SetValue(s string) {
	m.input.SetValue(s)
	m.vim.Reset(s)
	// A replacement (Ctrl+V, the external editor) bypasses the key
	// path, so an open slash picker would otherwise keep the query
	// from before the paste and complete over the new text.
	if m.commandActive {
		m.syncCommandQuery()
	}
	m.dirty()
}

// AddAttachment appends a pending attachment. Newest is last.
func (m *Model) AddAttachment(a core.PendingAttachment) {
	m.pending = append(m.pending, a)
	m.dirty()
}

// RemoveLastAttachment removes the most-recently-added pending
// attachment and returns it. Returns ok=false if pending is empty.
func (m *Model) RemoveLastAttachment() (core.PendingAttachment, bool) {
	if len(m.pending) == 0 {
		return core.PendingAttachment{}, false
	}
	i := len(m.pending) - 1
	last := m.pending[i]
	m.pending[i] = core.PendingAttachment{}
	if i == 0 {
		m.pending = nil
	} else {
		m.pending = m.pending[:i]
	}
	m.dirty()
	return last, true
}

// Attachments returns a copy of the current pending attachments.
func (m *Model) Attachments() []core.PendingAttachment {
	if len(m.pending) == 0 {
		return nil
	}
	out := make([]core.PendingAttachment, len(m.pending))
	copy(out, m.pending)
	return out
}

// HasAttachments reports whether the composer holds any pending files.
func (m *Model) HasAttachments() bool { return len(m.pending) != 0 }

// ClearAttachments removes all pending attachments.
func (m *Model) ClearAttachments() {
	if len(m.pending) == 0 {
		return
	}
	m.pending = nil
	m.dirty()
}

// SetUploading sets the uploading flag, which causes the chip row to
// render in muted style and certain inputs to be ignored.
func (m *Model) SetUploading(on bool) {
	if m.uploading == on {
		return
	}
	m.uploading = on
	m.dirty()
}

// SetEditingExternally sets whether Ctrl+E's editor is open, which
// causes Update() to refuse key input.
func (m *Model) SetEditingExternally(on bool) {
	if m.editingExternally == on {
		return
	}
	m.editingExternally = on
	m.dirty()
}

// EditingExternally reports whether Ctrl+E's editor is open.
func (m *Model) EditingExternally() bool { return m.editingExternally }

// Uploading reports whether an upload is currently in flight.
func (m *Model) Uploading() bool { return m.uploading }

// ToggleBroadcast flips the "also send to channel" flag and reports
// the new value. Bound to ctrl+o while composing a thread reply.
func (m *Model) ToggleBroadcast() bool {
	m.broadcast = !m.broadcast
	m.dirty()
	return m.broadcast
}

// SetBroadcast explicitly sets the "also send to channel" flag. The
// host clears it when a different thread opens so the toggle never
// silently carries over between threads.
func (m *Model) SetBroadcast(on bool) {
	if m.broadcast == on {
		return
	}
	m.broadcast = on
	m.dirty()
}

// Broadcast reports whether the next send will also post to the
// parent channel.
func (m Model) Broadcast() bool { return m.broadcast }

// CursorAtFirstLine reports whether the textarea cursor is on the
// first (topmost) line.
func (m *Model) CursorAtFirstLine() bool {
	return m.input.Line() == 0
}

// CursorAtLastLine reports whether the textarea cursor is on the
// last (bottom-most) line.
func (m *Model) CursorAtLastLine() bool {
	return m.input.Line() >= m.input.LineCount()-1
}

// MoveCursorToStart positions the cursor at column 0 of the first
// line.
func (m *Model) MoveCursorToStart() {
	for m.input.Line() > 0 {
		m.input.CursorUp()
	}
	m.input.CursorStart()
	m.dirty()
}

// MoveCursorToEnd positions the cursor at the end of the last line.
func (m *Model) MoveCursorToEnd() {
	for m.input.Line() < m.input.LineCount()-1 {
		m.input.CursorDown()
	}
	m.input.CursorEnd()
	m.dirty()
}

// Reset clears the visible composer: text, attachments, picker
// sessions, height, upload and broadcast flags. It deliberately does
// NOT touch the inactive draft map, so unrelated conversations keep
// their stored drafts. Called after a successful send/clear.
func (m *Model) Reset() {
	m.clearVisibleDraft()
}

// visualLineCount returns the number of visual lines the text occupies,
// accounting for soft wraps when a line exceeds the textarea width.
//
// When a logical line's width is an EXACT multiple of the wrap width
// AND the cursor lands at the very end (the common case during
// typing), the textarea moves the cursor to the start of a new line
// — its height-tracking treats that overflow as occupying an extra
// visual row. We mirror that here so autoGrow expands the visible
// height in lockstep. Without this, typing the wrap-width-th character
// leaves the textarea at height 1 with the cursor on a logical line 2
// that's blank in the viewport — the user sees their content vanish
// for one keystroke until the next keystroke pushes the count past
// the boundary.
func (m Model) visualLineCount() int {
	if m.input.Value() != "" && m.input.Width() <= 0 {
		return m.input.LineCount()
	}
	return visualLines(m.input.Value(), m.input.Width())
}

// visualLines is visualLineCount for any text wrapped at w (> 0).
func visualLines(val string, w int) int {
	if val == "" {
		return 1
	}
	lines := strings.Split(val, "\n")
	total := 0
	for i, line := range lines {
		lineWidth := lipgloss.Width(line)
		if lineWidth == 0 {
			total++
			continue
		}
		wrapped := (lineWidth + w - 1) / w // ceiling division
		// On the LAST logical line, a content width that is an exact
		// non-zero multiple of w means the next typed character lands
		// at column 0 of an additional visual row. Pre-grow the
		// height by one so the textarea's height-1 viewport doesn't
		// scroll to follow the cursor off-screen.
		if i == len(lines)-1 && lineWidth%w == 0 {
			wrapped++
		}
		total += wrapped
	}
	if total < 1 {
		total = 1
	}
	return total
}

// SetWidth updates the textarea's internal width so text wraps correctly.
//
// We deliberately wrap at `width - 5` rather than the strict content
// area (`width - 3`: border 1 + padding 2). The textarea's own line
// style uses Inline(true), so its bg paint covers only the chars
// behind text — trailing whitespace inside the textarea has no bg.
// View() wraps the textarea output in a lipgloss content style with
// Width(width-3) and Background(innerBG); the extra 2 cols beyond the
// textarea's width let that wrapper paint the trailing edge with the
// compose box's background so the bg flows cleanly to the inner-right
// padding. Without the 2-col margin, the right edge of the textarea
// shows the outer panel's background through.
func (m *Model) SetWidth(width int) {
	if m.width != width {
		m.width = width
		m.input.SetWidth(textareaWidth(width))
		m.dirty()
	}
}

// textareaWidth is the wrap width of the textarea in a composer of
// the given width (see SetWidth).
func textareaWidth(width int) int {
	return max(width-5, 10)
}

const draftViewLimit = 20

// draftViewEntry is a DraftView render and what it was drawn from.
type draftViewEntry struct {
	text        string
	chips       string
	placeholder string
	width       int
	view        string
}

// DraftView draws the draft of the conversation (teamID, channelID,
// threadTS), the visible one or a stored one, as a composer nobody is
// typing in: laid out like View(width, false), in muted colours.
// channelName names the conversation in the placeholder an empty draft
// shows. A split window that is not focused draws it, so its layout
// does not move when it takes focus.
func (m *Model) DraftView(teamID, channelID, threadTS, channelName string, width int) string {
	key := draftKey{teamID: teamID, channelID: channelID, threadTS: threadTS}
	if channelID == "" {
		key = draftKey{}
	}

	d := m.drafts[key]
	if key == m.activeKey {
		d = draft{text: m.input.Value(), attachments: m.pending}
	}

	entry := draftViewEntry{
		text:        d.text,
		chips:       chipKey(d.attachments),
		placeholder: placeholderFor(channelName),
		width:       width,
	}
	if m.draftViews == nil {
		m.draftViews = memcache.New[draftKey, draftViewEntry](draftViewLimit)
	}
	if cached, ok := m.draftViews.Get(key); ok && cached.withoutView() == entry {
		return cached.view
	}

	innerWidth := composeInnerWidth(width)
	body := lipgloss.NewStyle().
		Foreground(styles.TextMuted).
		Background(styles.SurfaceDark).
		Width(innerWidth).
		Render(entry.placeholder)
	if d.text != "" {
		wrap := textareaWidth(width)
		m.draftInput.SetWidth(wrap)
		m.draftInput.SetValue(d.text)
		m.draftInput.SetHeight(min(visualLines(d.text, wrap), composeMaxVisibleRows))
		body = lipgloss.NewStyle().
			Background(styles.SurfaceDark).
			Foreground(styles.TextMuted).
			Width(innerWidth).
			Render(m.draftInput.View())
	}

	entry.view = composeFrame(styles.ComposeBox, width, body, renderChips(d.attachments, true, width))
	m.draftViews.Set(key, entry, 1)
	return entry.view
}

// ClearDraftViews releases split-window render state without touching drafts.
func (m *Model) ClearDraftViews() {
	if m.draftViews != nil {
		m.draftViews = nil
		m.draftInput.Reset()
	}
}

func (e draftViewEntry) withoutView() draftViewEntry {
	e.view = ""
	return e
}

func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	keyMsg, isKey := msg.(tea.KeyMsg)

	if isKey && m.editingExternally {
		return m, nil
	}

	// Backspace at column 0 of an empty textarea removes the last
	// pending attachment instead of forwarding to the textarea.
	// Skipped while uploading or while a picker is active (those
	// have their own Backspace semantics).
	if isKey && !m.uploading && !m.PickerActive() &&
		len(m.pending) > 0 &&
		keyMsg.Key().Code == tea.KeyBackspace &&
		m.input.Value() == "" &&
		m.input.Line() == 0 &&
		m.input.Column() == 0 {
		m.RemoveLastAttachment()
		m.dirty()
		return m, nil
	}

	// If emoji picker is active, intercept keys (takes precedence over mention).
	if m.emojiActive && isKey {
		m2, cmd := m.handleEmojiKey(keyMsg)
		m2.dirty()
		return m2, cmd
	}
	// If mention picker is active, intercept keys.
	if m.mentionActive && isKey {
		m2, cmd := m.handleMentionKey(keyMsg)
		m2.dirty()
		return m2, cmd
	}
	// If channel picker is active, intercept keys. Mirrors the mention
	// picker exactly, including precedence: emoji > mention > channel.
	// In practice the three are mutually exclusive (each requires its
	// own trigger char and word boundary) but the precedence still
	// matters for the empty-trigger edge case.
	if m.channelActive && isKey {
		m2, cmd := m.handleChannelKey(keyMsg)
		m2.dirty()
		return m2, cmd
	}
	// Slash commands are last: "/" at column 0 never coincides with
	// @, #, or :, and a command token owns the keys until it closes.
	if m.commandActive && isKey {
		m2, cmd := m.handleCommandKey(keyMsg)
		m2.dirty()
		return m2, cmd
	}

	// Normal textarea update
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)

	// Check if @ was just typed at a word boundary
	if isKey && keyMsg.Key().Text == "@" {
		val := m.input.Value()
		cursorAbsPos := m.cursorPosition()
		// The @ is at cursorAbsPos-1 (just typed)
		atPos := cursorAbsPos - 1
		if atPos >= 0 && atPos < len(val) && val[atPos] == '@' {
			if atPos == 0 || val[atPos-1] == ' ' || val[atPos-1] == '\n' {
				m.mentionActive = true
				m.mentionStartCol = cursorAbsPos // cursor is after the @
				// Rebuild on open so usergroup entries reflect the
				// registry's current contents — the background
				// usergroups.list fetch may have landed after the
				// last SetUsers/SetActiveChannel rebuild.
				m.rebuildMentionUsers()
				m.mentionPicker.Open()
			}
		}
	}

	// Channel trigger: '#' at a word boundary, mirroring the @ logic
	// above. Sharing identical word-boundary semantics keeps "after a
	// space, newline, or at start-of-text" as the only place a # opens
	// the picker -- so URLs, anchors mid-word ("issue#42"), and so on
	// don't accidentally fire the popup.
	if isKey && keyMsg.Key().Text == "#" {
		val := m.input.Value()
		cursorAbsPos := m.cursorPosition()
		hashPos := cursorAbsPos - 1
		if hashPos >= 0 && hashPos < len(val) && val[hashPos] == '#' {
			if hashPos == 0 || val[hashPos-1] == ' ' || val[hashPos-1] == '\n' {
				m.channelActive = true
				m.channelStartCol = cursorAbsPos // cursor is after the #
				m.channelPicker.Open()
			}
		}
	}

	// Emoji trigger: ':' at word boundary, plus 2 query chars before the
	// popup opens. We re-check on every keystroke (cheap) so the popup
	// appears the moment the threshold is hit.
	m.maybeOpenEmojiPicker()
	if isKey {
		m.maybeOpenCommandPicker(keyMsg.Key().Text)
	} else if m.commandActive {
		// A paste or other non-key replacement landed in the textarea
		// while the slash picker was open. Re-read the token.
		m.syncCommandQuery()
	}

	m.autoGrow()
	// Conservative: bump version on every Update. The textarea's internal
	// state (cursor blink, content) almost always changes per call, so a
	// per-call bump is correct and cheaper than introspecting.
	m.dirty()
	return m, cmd
}

// cursorPosition computes the absolute byte offset of the cursor within
// the textarea's Value() string, using Line() (logical line number) and
// LineInfo() (column offset within the logical line, in rune space).
func (m Model) cursorPosition() int {
	val := m.input.Value()
	lines := strings.Split(val, "\n")
	pos := 0
	curLine := m.input.Line()
	for i := 0; i < curLine && i < len(lines); i++ {
		pos += len(lines[i]) + 1 // +1 for \n
	}
	// Get the rune offset within the current line
	li := m.input.LineInfo()
	col := li.StartColumn + li.ColumnOffset
	// Convert rune offset to byte offset within this line
	if curLine < len(lines) {
		runes := []rune(lines[curLine])
		if col > len(runes) {
			col = len(runes)
		}
		pos += len(string(runes[:col]))
	}
	return pos
}

// setInputCursor places the textarea cursor at byteOffset in the current
// value. Completions rebuild the buffer with SetValue, which leaves the
// cursor at the end of the text; this puts it back at the end of the
// inserted completion, on the correct line of a multi-line draft.
func (m *Model) setInputCursor(byteOffset int) {
	val := m.input.Value()
	if byteOffset < 0 {
		byteOffset = 0
	}
	if byteOffset > len(val) {
		byteOffset = len(val)
	}
	prefix := val[:byteOffset]
	line := strings.Count(prefix, "\n")
	lineStart := 0
	if i := strings.LastIndexByte(prefix, '\n'); i >= 0 {
		lineStart = i + 1
	}
	col := utf8.RuneCountInString(prefix[lineStart:])
	if n := m.input.LineCount(); n > 0 && line >= n {
		line = n - 1
	}

	m.input.MoveToBegin()
	// CursorDown steps through visual rows, so a soft-wrapped line takes
	// several calls before the logical line advances. Stop if a step
	// cannot move (the cursor is already as far down as the buffer goes).
	for m.input.Line() < line {
		prevLine, prevCol := m.input.Line(), m.input.Column()
		m.input.CursorDown()
		if m.input.Line() == prevLine && m.input.Column() == prevCol {
			break
		}
	}
	m.input.SetCursorColumn(col)
	m.dirty()
}

// composeMaxVisibleRows caps the on-screen height of the compose box.
// Beyond this, the textarea scrolls internally rather than pushing the
// messages pane off-screen. Decoupled from textarea.MaxHeight (the
// logical-line content cap) so users can compose drafts longer than
// what fits on screen.
const composeMaxVisibleRows = 20

// autoGrow adjusts the textarea height to match the visual line count.
func (m *Model) autoGrow() {
	lines := m.visualLineCount()
	if lines < 1 {
		lines = 1
	}
	if lines > composeMaxVisibleRows {
		lines = composeMaxVisibleRows
	}
	if m.input.Height() != lines {
		// SetHeight alone is sufficient for the modern textarea
		// library to reflow its viewport. Earlier versions required
		// a follow-up SetValue to force a recalculation, but that
		// resets the cursor (a real bug for any keystroke that moves
		// the cursor while also triggering a height change — e.g.,
		// Up arrow on a multi-line draft).
		m.input.SetHeight(lines)
	}
}

// isCtrl reports whether mod represents Ctrl held, ignoring lock-state
// bits (NumLock/CapsLock/ScrollLock) that ride along on terminals
// implementing the Kitty Keyboard Protocol.
func isCtrl(mod tea.KeyMod) bool {
	return mod&^(tea.ModCapsLock|tea.ModNumLock|tea.ModScrollLock) == tea.ModCtrl
}

// handleMentionKey processes key events when the mention picker is active.
func (m Model) handleMentionKey(msg tea.KeyMsg) (Model, tea.Cmd) {
	k := msg.Key()
	switch {
	case k.Code == tea.KeyUp || (k.Code == 'p' && isCtrl(k.Mod)):
		m.mentionPicker.MoveUp()
		return m, nil

	case k.Code == tea.KeyDown || (k.Code == 'n' && isCtrl(k.Mod)):
		m.mentionPicker.MoveDown()
		return m, nil

	case k.Code == tea.KeyEnter || k.Code == tea.KeyTab:
		result := m.mentionPicker.Select()
		if result != nil {
			m.insertMention(result)
		}
		m.mentionActive = false
		m.mentionPicker.Close()
		return m, nil

	case k.Code == tea.KeyEscape:
		m.mentionActive = false
		m.mentionPicker.Close()
		return m, nil

	case k.Code == tea.KeyBackspace:
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		pos := m.cursorPosition()
		if pos < m.mentionStartCol {
			m.mentionActive = false
			m.mentionPicker.Close()
		} else {
			m.updateMentionQuery()
		}
		m.autoGrow()
		return m, cmd

	case len(k.Text) > 0:
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		m.updateMentionQuery()
		m.autoGrow()
		return m, cmd

	default:
		m.mentionActive = false
		m.mentionPicker.Close()
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		m.autoGrow()
		return m, cmd
	}
}

// updateMentionQuery extracts the text between the @ trigger and the cursor
// and updates the mention picker's filter query.
func (m *Model) updateMentionQuery() {
	val := m.input.Value()
	pos := m.cursorPosition()
	if pos > len(val) {
		pos = len(val)
	}
	if m.mentionStartCol > pos {
		m.mentionActive = false
		m.mentionPicker.Close()
		return
	}
	query := val[m.mentionStartCol:pos]
	m.mentionPicker.SetQuery(query)
}

// sharesName reports whether id is a user called name and another user
// has the same name. "@Name" could reach either of them, and which one
// can change with every SetUsers, so such a mention stays <@ID>.
func (m *Model) sharesName(id, name string) bool {
	isUser, shared := false, false
	for _, u := range m.users {
		if u.DisplayName != name {
			continue
		}
		if u.ID == id {
			isUser = true
		} else {
			shared = true
		}
	}
	return isUser && shared
}

// insertMention replaces the @query text with the selected mention.
func (m *Model) insertMention(result *mentionpicker.MentionResult) {
	val := m.input.Value()
	pos := m.cursorPosition()
	atPos := m.mentionStartCol - 1
	if atPos < 0 {
		atPos = 0
	}
	before := val[:atPos]
	after := ""
	if pos < len(val) {
		after = val[pos:]
	}
	mention := "@" + result.DisplayName
	if m.sharesName(result.UserID, result.DisplayName) {
		mention = "<@" + result.UserID + ">"
	}
	inserted := mention + " "
	m.input.SetValue(before + inserted + after)
	// SetValue parks the cursor at the end of the whole draft.
	m.setInputCursor(len(before) + len(inserted))
}

// handleChannelKey processes key events when the channel picker is active.
// Mirrors handleMentionKey one-to-one; kept as a separate method so the
// two pickers can diverge later (e.g. a different completion glyph)
// without entangling their state machines.
func (m Model) handleChannelKey(msg tea.KeyMsg) (Model, tea.Cmd) {
	k := msg.Key()
	switch {
	case k.Code == tea.KeyUp || (k.Code == 'p' && isCtrl(k.Mod)):
		m.channelPicker.MoveUp()
		return m, nil

	case k.Code == tea.KeyDown || (k.Code == 'n' && isCtrl(k.Mod)):
		m.channelPicker.MoveDown()
		return m, nil

	case k.Code == tea.KeyEnter || k.Code == tea.KeyTab:
		result := m.channelPicker.Select()
		if result != nil {
			m.insertChannel(result)
		}
		m.channelActive = false
		m.channelPicker.Close()
		return m, nil

	case k.Code == tea.KeyEscape:
		m.channelActive = false
		m.channelPicker.Close()
		return m, nil

	case k.Code == tea.KeyBackspace:
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		pos := m.cursorPosition()
		if pos < m.channelStartCol {
			m.channelActive = false
			m.channelPicker.Close()
		} else {
			m.updateChannelQuery()
		}
		m.autoGrow()
		return m, cmd

	case len(k.Text) > 0:
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		m.updateChannelQuery()
		m.autoGrow()
		return m, cmd

	default:
		m.channelActive = false
		m.channelPicker.Close()
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		m.autoGrow()
		return m, cmd
	}
}

// updateChannelQuery extracts the text between the # trigger and the
// cursor and updates the channel picker's filter query.
func (m *Model) updateChannelQuery() {
	val := m.input.Value()
	pos := m.cursorPosition()
	if pos > len(val) {
		pos = len(val)
	}
	if m.channelStartCol > pos {
		m.channelActive = false
		m.channelPicker.Close()
		return
	}
	query := val[m.channelStartCol:pos]
	m.channelPicker.SetQuery(query)
}

// insertChannel replaces the #query text with the selected channel name
// (preserving the visible "#name" form). The actual <#CHANNELID> wire
// translation happens at send time in TranslateMentionsForSend so the
// user sees a readable draft.
func (m *Model) insertChannel(result *channelpicker.ChannelResult) {
	val := m.input.Value()
	pos := m.cursorPosition()
	hashPos := m.channelStartCol - 1
	if hashPos < 0 {
		hashPos = 0
	}
	before := val[:hashPos]
	after := ""
	if pos < len(val) {
		after = val[pos:]
	}
	inserted := "#" + result.Name + " "
	m.input.SetValue(before + inserted + after)
	// SetValue parks the cursor at the end of the whole draft.
	m.setInputCursor(len(before) + len(inserted))
}

// SetChannels provides the list of workspace channels for # autocomplete.
// Mirrors SetUsers: stores the list, pushes it into the picker, and
// builds the reverse map used by TranslateMentionsForSend.
func (m *Model) SetChannels(channels []channelpicker.Channel) {
	m.channels = channels
	m.channelPicker.SetChannels(channels)
	m.reverseChannels = make(map[string]string)
	for _, c := range channels {
		if c.Name != "" {
			m.reverseChannels[c.Name] = c.ID
		}
	}
	m.mentionDataChanged()
}

// IsChannelActive returns whether the channel picker is currently showing.
func (m Model) IsChannelActive() bool { return m.channelActive }

// CloseChannel dismisses the channel picker without selecting.
func (m *Model) CloseChannel() {
	m.channelActive = false
	m.channelPicker.Close()
}

// ChannelPickerView returns the rendered channel picker dropdown, or "" if not active.
func (m Model) ChannelPickerView(width int) string {
	if !m.channelActive {
		return ""
	}
	// m is a copy; the width is the popup width the caller allots this frame.
	m.channelPicker.SetWidth(width)
	return m.channelPicker.View()
}

// channelPickerStyles maps the current theme onto the channel picker.
func channelPickerStyles() channelpicker.Styles {
	return channelpicker.Styles{
		Chrome: messages.ChromeStyles(),
		Name:   lipgloss.NewStyle().Foreground(styles.TextPrimary),
	}
}

// SetCommandSource is the list the slash picker pulls when "/" is typed.
// Both composers share the App's source. Nil leaves the picker closed.
func (m *Model) SetCommandSource(src commandpicker.SourceFunc) {
	m.commandPicker.SetSource(src)
}

// IsCommandActive reports whether the slash-command picker is showing.
func (m Model) IsCommandActive() bool { return m.commandActive }

// CloseCommand dismisses the slash picker without completing.
func (m *Model) CloseCommand() {
	m.commandActive = false
	m.commandPicker.Close()
}

// CommandPickerView returns the rendered slash picker, or "" when it
// is not active.
func (m Model) CommandPickerView(width int) string {
	if !m.commandActive {
		return ""
	}
	m.commandPicker.SetWidth(width)
	return m.commandPicker.View()
}

// PickerActive reports whether any composer popup is open: emoji,
// mention, channel, or slash command.
func (m Model) PickerActive() bool {
	return m.emojiActive || m.mentionActive || m.channelActive || m.commandActive
}

// DismissPicker closes the open popup and reports whether there was one.
// Emoji wins when more than one is somehow active, matching PopupView.
func (m *Model) DismissPicker() bool {
	switch {
	case m.emojiActive:
		m.CloseEmoji()
	case m.mentionActive:
		m.CloseMention()
	case m.channelActive:
		m.CloseChannel()
	case m.commandActive:
		m.CloseCommand()
	default:
		return false
	}
	m.dirty()
	return true
}

// PopupView returns the open popup, or "" when none is. Emoji, mention,
// channel, then slash command — the same order the key handler gives them.
func (m Model) PopupView(width int) string {
	if v := m.EmojiPickerView(width); v != "" {
		return v
	}
	if v := m.MentionPickerView(width); v != "" {
		return v
	}
	if v := m.ChannelPickerView(width); v != "" {
		return v
	}
	return m.CommandPickerView(width)
}

// commandPickerStyles maps the current theme onto the slash picker.
func commandPickerStyles() commandpicker.Styles {
	return commandpicker.Styles{
		Chrome: messages.ChromeStyles(),
		Name:   lipgloss.NewStyle().Foreground(styles.TextPrimary),
		Detail: lipgloss.NewStyle().Foreground(styles.TextMuted),
	}
}

// handleCommandKey processes keys while the slash picker is open.
// Tab or Enter completes; Esc closes; a space (or any whitespace) is
// typed and closes, so the command is not run.
func (m Model) handleCommandKey(msg tea.KeyMsg) (Model, tea.Cmd) {
	if res := m.commandPicker.HandleKey(msg); res.Handled {
		if res.Completed {
			m.insertCommand(res.Name)
		}
		if !m.commandPicker.IsVisible() {
			m.commandActive = false
		}
		m.autoGrow()
		return m, nil
	}
	k := msg.Key()
	switch {
	case k.Code == tea.KeyBackspace:
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		m.syncCommandQuery()
		m.autoGrow()
		return m, cmd
	case len(k.Text) > 0:
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		m.syncCommandQuery()
		m.autoGrow()
		return m, cmd
	default:
		m.commandActive = false
		m.commandPicker.Close()
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		m.autoGrow()
		return m, cmd
	}
}

// maybeOpenCommandPicker opens the slash picker when typed is the whole
// composer and it is a command token: "/" at column 0 of what was an
// empty box, with no whitespace yet. A paste of "/giphy" counts. Anything
// already in the box, or a source with nothing to show, stays closed.
func (m *Model) maybeOpenCommandPicker(typed string) {
	if m.commandActive || typed == "" || m.PickerActive() {
		return
	}
	val := m.input.Value()
	if val != typed || val == "" || val[0] != '/' {
		return
	}
	if m.cursorPosition() != len(val) {
		return
	}
	if strings.IndexFunc(val, unicode.IsSpace) >= 0 {
		return
	}
	if !m.commandPicker.Open() {
		return
	}
	m.commandActive = true
	m.commandStartCol = 1
	if len(val) > 1 {
		m.commandPicker.SetQuery(val[1:])
	}
}

func (m *Model) syncCommandQuery() {
	val := m.input.Value()
	pos := m.cursorPosition()
	if pos > len(val) {
		pos = len(val)
	}
	// The token is only the leading "/name" the cursor is still inside.
	// Whitespace before the cursor means the name is finished (a paste
	// of the arguments, or a typed space), so the picker must close
	// rather than complete over that text.
	if pos < 1 || val == "" || val[0] != '/' || strings.IndexFunc(val[:pos], unicode.IsSpace) >= 0 {
		m.commandActive = false
		m.commandPicker.Close()
		return
	}
	m.commandStartCol = 1
	m.commandPicker.SetQuery(val[1:pos])
}

// insertCommand replaces the in-progress "/query" with "/name ".
func (m *Model) insertCommand(name string) {
	if !strings.HasPrefix(name, "/") {
		name = "/" + name
	}
	val := m.input.Value()
	pos := m.cursorPosition()
	if pos > len(val) {
		pos = len(val)
	}
	start := m.commandStartCol - 1
	if start < 0 {
		start = 0
	}
	if start > len(val) {
		start = len(val)
	}
	if pos < start {
		pos = start
	}
	before := val[:start]
	after := val[pos:]
	inserted := name + " "
	m.input.SetValue(before + inserted + after)
	m.setInputCursor(len(before) + len(inserted))
}

// SetUsers provides the list of workspace users for mention autocomplete.
// The stored list is the canonical workspace roster; the derived
// []mentionpicker.User pushed to the embedded picker is recomputed by
// rebuildMentionUsers, which carries IsExternal forward and computes
// InChannel from the active channel's member set (if loaded).
func (m *Model) SetUsers(users []mentionpicker.User) {
	m.users = users
	m.reverseNames = make(map[string]string)
	for _, u := range users {
		if u.DisplayName != "" {
			m.reverseNames[u.DisplayName] = u.ID
		}
	}
	if m.spelling != nil {
		m.spelling.names = nil
	}
	m.mentionDataChanged()
	m.rebuildMentionUsers()
}

// SetUserGroups provides the active workspace's Slack usergroups for
// @handle autocomplete and send-time <!subteam^SID|@handle> translation.
func (m *Model) SetUserGroups(groups map[string]string) {
	m.userGroups = usergroups.Copy(groups)
	m.mentionDataChanged()
	m.rebuildMentionUsers()
}

// SetActiveChannel tells the compose model which channel context to
// use when computing InChannel for the mention picker. Reselecting the
// same channel leaves the membership pin and the picker unchanged.
//
// This is mention-membership context ONLY; it deliberately does not
// touch draft storage. Drafts are bound independently via
// SetDraftContext, because the main-pane channel does not identify a
// thread composer's conversation.
func (m *Model) SetActiveChannel(channelID string) {
	if m.activeChannelID == channelID {
		return
	}
	// Promote before demoting: the outgoing snapshot must not evict the
	// one we're about to use when the inactive cache is full.
	m.memberships.pin(channelID)
	m.memberships.unpin(m.activeChannelID)
	m.activeChannelID = channelID
	m.rebuildMentionUsers()
}

// ActiveChannel returns the channel ID currently active for
// mention-picker context.
func (m *Model) ActiveChannel() string { return m.activeChannelID }

// SetDraftContext points the composer at the conversation its visible
// draft belongs to. teamID/channelID/threadTS identify that
// conversation; an empty threadTS means a channel/DM composer. The
// previous key's draft is saved into the inactive map first (when it
// had a valid key), and the new key's stored draft is restored into
// the visible composer.
//
// An empty channelID detaches the composer: the prior valid draft is
// saved, the visible state is cleared, and nothing is stored under an
// empty channel. Calling with the same key is a no-op that preserves
// text, cursor, and any open pickers. A non-empty teamID is not
// required (startup may not know it yet): when the current key has an
// unknown team and the new key resolves it for the same channel/thread,
// the composer rebinds in place and keeps its draft.
func (m *Model) SetDraftContext(teamID, channelID, threadTS string) {
	next := draftKey{teamID: teamID, channelID: channelID, threadTS: threadTS}
	if channelID == "" {
		// A detached composer has no identity: threadTS/teamID are
		// meaningless without a channel, so normalize so repeated
		// detach calls collapse to a no-op.
		next = draftKey{}
	}
	if next == m.activeKey {
		return // same conversation: preserve text, cursor, pickers
	}
	// Startup rebind: the composer may be bound before its workspace is
	// known, so a later call carries the same channel/thread but a
	// newly-resolved teamID. Adopt the new key in place instead of
	// treating it as a different conversation and losing the draft.
	// Only an unknown team resolving to a known one is a rebind; two
	// known teams are a real workspace switch and must isolate drafts,
	// and a known team never migrates to an unknown/empty team.
	if next.channelID != "" &&
		next.channelID == m.activeKey.channelID &&
		next.threadTS == m.activeKey.threadTS &&
		m.activeKey.teamID == "" && next.teamID != "" {
		m.activeKey = next
		return
	}

	// Save the outgoing conversation's visible state and clear the
	// visible composer. A valid key (non-empty channelID) stores the
	// draft; a detached composer has no slot.
	m.saveVisibleDraft()
	m.clearVisibleDraft()

	// Restore the incoming conversation's stored draft.
	if channelID != "" {
		if d, ok := m.drafts[next]; ok {
			m.restoreDraft(d)
			delete(m.drafts, next) // only inactive slots stay in the map
		}
	}
	m.activeKey = next
}

// saveVisibleDraft moves the visible composer state into the inactive
// map under the current key, when that key addresses a real
// conversation. Empty drafts don't create entries.
func (m *Model) saveVisibleDraft() {
	if m.activeKey.channelID == "" {
		return
	}
	d := draft{text: m.input.Value(), attachments: m.pending}
	if d.isEmpty() {
		delete(m.drafts, m.activeKey)
		return
	}
	m.drafts[m.activeKey] = d
	m.pending = nil
}

// clearVisibleDraft resets the visible transient composer state:
// text, attachments, picker sessions, upload/broadcast flags, and
// height. Inactive map entries are untouched. Used when the composer
// is detached or its conversation is swapped out.
func (m *Model) clearVisibleDraft() {
	m.input.Reset()
	m.input.SetHeight(1)
	m.vim.Reset("")
	m.closePickers()
	m.pending = nil
	m.uploading = false
	m.broadcast = false
	m.preview = false
	m.dirty()
}

// restoreDraft moves an inactive draft into the visible composer and
// takes ownership of its attachment slice.
func (m *Model) restoreDraft(d draft) {
	m.input.SetValue(d.text)
	m.vim.Reset(d.text)
	m.pending = d.attachments
	// Recompute the visible height for the restored text; SetValue
	// already recalcs internally, but autoGrow enforces our row cap.
	m.autoGrow()
	m.dirty()
}

// OfferDraft makes text the draft of the conversation (teamID,
// channelID, threadTS) — the visible composer when that is the
// conversation it is bound to, otherwise the stored inactive draft — but
// only when that conversation has no draft (no text, no attachments), so
// it never overwrites something newer. Reports whether it wrote. Puts a
// slash command that did not run back, and pre-fills /msg's text.
func (m *Model) OfferDraft(teamID, channelID, threadTS, text string) bool {
	if channelID == "" || text == "" {
		return false
	}
	key := draftKey{teamID: teamID, channelID: channelID, threadTS: threadTS}
	if key == m.activeKey {
		if m.input.Value() != "" || len(m.pending) > 0 {
			return false
		}
		m.restoreDraft(draft{text: text})
		return true
	}
	if d, ok := m.drafts[key]; ok && !d.isEmpty() {
		return false
	}
	m.drafts[key] = draft{text: text}
	return true
}

// Slot is one conversation's composer text, as draft sync reads it.
type Slot struct {
	TeamID, ChannelID, ThreadTS string
	Text                        string
	// Visible is the slot on screen (the composer is bound to it).
	Visible bool
}

// Slots lists every conversation this composer holds: the bound one,
// even empty, then each stored one. A detached composer has no bound slot.
func (m *Model) Slots() []Slot {
	out := make([]Slot, 0, len(m.drafts)+1)
	if k := m.activeKey; k.channelID != "" {
		out = append(out, Slot{k.teamID, k.channelID, k.threadTS, m.input.Value(), true})
	}
	for k, d := range m.drafts {
		out = append(out, Slot{k.teamID, k.channelID, k.threadTS, d.text, false})
	}
	return out
}

// SlotText returns the text held for a conversation and whether it is
// the visible one. A conversation with nothing stored reads "".
func (m *Model) SlotText(teamID, channelID, threadTS string) (string, bool) {
	key := draftKey{teamID: teamID, channelID: channelID, threadTS: threadTS}
	if channelID != "" && key == m.activeKey {
		return m.input.Value(), true
	}
	return m.drafts[key].text, false
}

// ApplyRemoteDraft writes text, the conversation's draft from Slack, into
// its slot. A stored slot is overwritten (text "" clears its text and
// keeps its attachments); the visible composer is written only when it
// is empty, so text on screen is never replaced. The caller decides
// whether the slot may change at all (draft sync compares it with what
// Slack last had). Reports whether it wrote.
func (m *Model) ApplyRemoteDraft(teamID, channelID, threadTS, text string) bool {
	if channelID == "" {
		return false
	}
	key := draftKey{teamID: teamID, channelID: channelID, threadTS: threadTS}
	if key == m.activeKey {
		if text == "" || m.input.Value() != "" {
			return false
		}
		m.input.SetValue(text)
		m.autoGrow()
		m.dirty()
		return true
	}
	d := m.drafts[key]
	d.text = text
	if d.isEmpty() {
		delete(m.drafts, key)
	} else {
		m.drafts[key] = d
	}
	return true
}

// ClearSlot empties a conversation's text, visible or not, keeping its
// attachments.
func (m *Model) ClearSlot(teamID, channelID, threadTS string) {
	if channelID == "" {
		return
	}
	key := draftKey{teamID: teamID, channelID: channelID, threadTS: threadTS}
	if key == m.activeKey {
		m.closePickers()
		m.input.Reset()
		m.vim.Reset("")
		m.input.SetHeight(1)
		m.dirty()
		return
	}
	m.ApplyRemoteDraft(teamID, channelID, threadTS, "")
}

// closePickers ends every completion session (mention, channel, emoji)
// so no stale start-offset survives a text replacement. A leftover
// offset indexing a shorter value is the slice-bounds panic source.
func (m *Model) closePickers() {
	m.mentionActive = false
	m.mentionPicker.Close()
	m.channelActive = false
	m.channelPicker.Close()
	m.emojiActive = false
	m.emojiPicker.Close()
	m.commandActive = false
	m.commandPicker.Close()
}

const inactiveMembershipLimit = 20

// A nil member set means membership is unknown; a non-nil empty set means
// the channel has no members. Snapshots are immutable once published.
type memberSet map[string]struct{}

type pinnedMembership struct {
	members memberSet
	refs    int
}

// MembershipStore shares channel snapshots among composers on the UI goroutine.
// The zero value is ready to use. Only inactive snapshots count against the LRU.
type MembershipStore struct {
	pinned   map[string]pinnedMembership
	inactive *memcache.Cache[string, memberSet]
}

func (s *MembershipStore) members(channelID string) memberSet {
	if p, ok := s.pinned[channelID]; ok {
		return p.members
	}
	if s.inactive != nil {
		set, _ := s.inactive.Get(channelID)
		return set
	}
	return nil
}

func (s *MembershipStore) pin(channelID string) {
	if channelID == "" {
		return
	}
	if p, ok := s.pinned[channelID]; ok {
		p.refs++
		s.pinned[channelID] = p
		return
	}
	set := s.members(channelID)
	if set != nil {
		s.inactive.Delete(channelID)
	}
	if s.pinned == nil {
		s.pinned = make(map[string]pinnedMembership)
	}
	s.pinned[channelID] = pinnedMembership{members: set, refs: 1}
}

func (s *MembershipStore) unpin(channelID string) {
	if channelID == "" {
		return
	}
	p := s.pinned[channelID]
	p.refs--
	if p.refs > 0 {
		s.pinned[channelID] = p
		return
	}
	delete(s.pinned, channelID)
	if p.members != nil {
		s.remember(channelID, p.members)
	}
}

func (s *MembershipStore) remember(channelID string, set memberSet) {
	if s.inactive == nil {
		s.inactive = memcache.New[string, memberSet](inactiveMembershipLimit)
	}
	s.inactive.Set(channelID, set, 1)
}

// Set publishes a snapshot built from memberIDs. An empty slice records
// known-empty membership. Composers using the channel must refresh their picker.
func (s *MembershipStore) Set(channelID string, memberIDs []string) {
	set := make(memberSet, len(memberIDs))
	for _, id := range memberIDs {
		set[id] = struct{}{}
	}
	if p, ok := s.pinned[channelID]; ok {
		p.members = set
		s.pinned[channelID] = p
	} else {
		s.remember(channelID, set)
	}
}

// ClearInactive drops retained snapshots after the composers detach on a
// workspace switch.
func (s *MembershipStore) ClearInactive() {
	if s.inactive != nil {
		s.inactive.Clear()
	}
}

// SetChannelMembership records a snapshot and updates this composer's picker
// when channelID is active. Recently visited channels retain their snapshots.
func (m *Model) SetChannelMembership(channelID string, memberIDs []string) {
	m.memberships.Set(channelID, memberIDs)
	m.RefreshChannelMembership(channelID)
}

// RefreshChannelMembership updates the picker after a shared snapshot changes.
func (m *Model) RefreshChannelMembership(channelID string) {
	if channelID == m.activeChannelID {
		m.rebuildMentionUsers()
	}
}

// MentionUsers returns the most recent derived user list handed to
// the embedded picker. Intended for tests.
func (m *Model) MentionUsers() []mentionpicker.User {
	return m.mentionPicker.Users()
}

// ChannelPicks returns the channel list most recently handed to SetChannels,
// which is what "#" autocomplete offers. Intended for tests.
func (m *Model) ChannelPicks() []channelpicker.Channel {
	return m.channels
}

// rebuildMentionUsers recomputes the derived []mentionpicker.User
// for the active channel and pushes it to the embedded picker.
//
// Rules:
//   - If membership data for activeChannelID is not yet loaded, every
//     user defaults to InChannel=true (preserves today's behavior on
//     first switch; spec's "Loading state" section).
//   - If membership is loaded, InChannel = userID ∈ memberIDs.
//   - External users that are NOT in the active channel are omitted
//     entirely (spec's "External user visibility rule" — no
//     "(ext) (not in channel)" combination).
func (m *Model) rebuildMentionUsers() {
	members := m.memberships.members(m.activeChannelID)

	derived := make([]mentionpicker.User, 0, len(m.users))
	for _, u := range m.users {
		inCh := true
		if members != nil {
			_, inCh = members[u.ID]
		}
		if u.IsExternal && !inCh {
			continue
		}
		if u.Deactivated {
			continue
		}
		u.InChannel = inCh
		derived = append(derived, u)
	}
	// Usergroups (@backend-team etc.) come from the active workspace's
	// usergroup map rather than m.users: they aren't channel members,
	// and pinging one is channel-agnostic, so they bypass the membership
	// filter and always rank in the in-channel tier. The "usergroup:"
	// ID prefix keeps them out of the <@UID> translation path —
	// TranslateMentionsForSend maps their handle via m.userGroups
	// instead.
	for id, handle := range m.userGroups {
		derived = append(derived, mentionpicker.User{
			ID:          "usergroup:" + id,
			DisplayName: handle,
			Username:    handle,
			InChannel:   true,
		})
	}
	m.mentionPicker.SetUsers(derived)
}

// IsMentionActive returns whether the mention picker is currently showing.
func (m Model) IsMentionActive() bool {
	return m.mentionActive
}

// CloseMention dismisses the mention picker without selecting.
func (m *Model) CloseMention() {
	m.mentionActive = false
	m.mentionPicker.Close()
}

// sendMention is one name TranslateMentionsForSend rewrites: trigger
// is the leading character ('@' for users/specials, '#' for channels);
// name is what follows; replacement is the wire form. rank breaks ties
// when two kinds of mention share a name (a user and a usergroup can
// both be "@design") -- lower wins.
type sendMention struct {
	trigger     byte
	name        string
	replacement string
	rank        int
}

// mentionDataChanged drops the cached mention list after a write of
// the data sendMentions builds it from.
func (m *Model) mentionDataChanged() {
	m.sendEntries = nil
	m.mentionGen++
}

// sendMentions returns every mention the box translates, in the order
// TranslateMentionsForSend tries them. The list is built once per
// change of mention data (sorting a large workspace's users costs
// milliseconds) and shared: callers must not modify it.
func (m *Model) sendMentions() []sendMention {
	if m.sendEntries != nil {
		return m.sendEntries
	}
	const (
		rankSpecial = iota
		rankUser
		rankUserGroup
		rankChannel
	)

	var entries []sendMention

	// Special @ mentions
	entries = append(entries,
		sendMention{'@', "here", "<!here>", rankSpecial},
		sendMention{'@', "channel", "<!channel>", rankSpecial},
		sendMention{'@', "everyone", "<!everyone>", rankSpecial},
	)

	// User mentions
	for name, userID := range m.reverseNames {
		entries = append(entries, sendMention{'@', name, "<@" + userID + ">", rankUser})
	}

	// Usergroup mentions. Like channels below, we emit the labeled
	// wire form <!subteam^SID|@handle> so the optimistically-added
	// echo renders the handle even if the server echo arrives before
	// usergroups.list refreshes this workspace's map.
	// On Enterprise Grid two member workspaces can each have a group
	// with the same handle (#214). Keep one per handle, lowest ID: the
	// labeled replacement contains "@handle", so a second entry would
	// match inside it and nest one token in another. Which group wins
	// is arbitrary; preferring the current workspace's would need the
	// owning team per group.
	ids := make([]string, 0, len(m.userGroups))
	for id := range m.userGroups {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	seenHandle := map[string]bool{}
	for _, id := range ids {
		handle := m.userGroups[id]
		if seenHandle[handle] {
			continue
		}
		seenHandle[handle] = true
		entries = append(entries, sendMention{'@', handle, "<!subteam^" + id + "|@" + handle + ">", rankUserGroup})
	}

	// Channel mentions. We emit <#CHANNELID|name> rather than the
	// shorter <#CHANNELID> because the messages-pane renderer uses
	// the regex `<#[A-Z0-9]+\|([^>]+)>` to recover the display name --
	// without the embedded name, the user's own optimistically-added
	// message would render as the raw "<#CID>" until the next reload.
	// Slack accepts both forms on the wire and normalizes echoes
	// to the |name form anyway.
	for name, channelID := range m.reverseChannels {
		entries = append(entries, sendMention{'#', name, "<#" + channelID + "|" + name + ">", rankChannel})
	}

	// Sort by name length descending. This lives across both trigger
	// kinds because the substring-corruption concern is per-trigger:
	// the loop in TranslateMentionsForSend builds the search needle as
	// trigger+name, so a longer @name still won't collide with a
	// shorter #name even when they share the same suffix.
	//
	// sort.Slice is unstable and the entries above come out of map
	// iteration, so equal-length names need an explicit tie-break or
	// the same text translates to different wire forms run to run.
	// Earlier entries win: TranslateMentionsForSend rewrites every
	// occurrence, so by the time a later entry with the same name is
	// tried, the text no longer contains it. Precedence is rank (a name
	// shared by a person and a usergroup resolves to the person), then
	// name, then replacement to settle same-rank duplicates.
	sort.Slice(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if len(a.name) != len(b.name) {
			return len(a.name) > len(b.name)
		}
		if a.rank != b.rank {
			return a.rank < b.rank
		}
		if a.name != b.name {
			return a.name < b.name
		}
		return a.replacement < b.replacement
	})
	m.sendEntries = entries
	return entries
}

// endsMention reports whether a mention ending at end stops at a word
// boundary, so #general doesn't match inside #general-help, etc.
func endsMention(text string, end int) bool {
	if end >= len(text) {
		return true
	}
	next := text[end]
	return next == ' ' || next == '\n' || next == '\t' || next == ',' || next == '.' || next == '!' || next == '?' || next == ':' || next == ';' || next == ')' || next == '>'
}

// TranslateMentionsForSend replaces @DisplayName with <@UserID> and
// #channel-name with <#CHANNELID> in the text. Both kinds of mention
// share one translation pass because they share the same word-boundary
// and longest-first sorting concerns -- e.g., a longer channel name
// must be tried before a shorter one with the same prefix, and a user
// named "here" (if such a thing existed) must not match inside @heretic.
func (m *Model) TranslateMentionsForSend(text string) string {
	for _, e := range m.sendMentions() {
		mention := string(e.trigger) + e.name
		searchFrom := 0
		for {
			rel := strings.Index(text[searchFrom:], mention)
			if rel < 0 {
				break
			}
			idx := searchFrom + rel
			end := idx + len(mention)
			if !endsMention(text, end) || insideWireMention(text, idx) {
				searchFrom = end
				continue
			}
			text = text[:idx] + e.replacement + text[end:]
			searchFrom = idx + len(e.replacement)
		}
	}

	return text
}

// wireMentionRe matches the mention tokens TranslateMentionsForSend
// emits, plus the unlabeled forms other clients send: <@UID>,
// <#CID|name> / <#CID>, <!here> and friends, <!subteam^SID|@handle>.
var wireMentionRe = regexp.MustCompile(`<@([A-Z0-9]+)(?:\|[^>]*)?>|<#([A-Z0-9]+)(?:\|([^>]*))?>|<!(here|channel|everyone)(?:\|[^>]*)?>|<!subteam\^([A-Z0-9]+)(?:\|[^>]*)?>`)

// wireMentionPrefixRe matches one of those tokens, or a Matrix user's
// <@@name:server>, at the start of a text.
var wireMentionPrefixRe = regexp.MustCompile(`^(?:` + wireMentionRe.String() + `|<@@[^<>\s]+>)`)

// insideWireMention reports whether text[idx] is inside a mention token.
// A user named "U1" or "bob" must not match in <@U1> or <@@bob:server>.
func insideWireMention(text string, idx int) bool {
	start := strings.LastIndexByte(text[:idx], '<')
	if start < 0 {
		return false
	}
	return start+len(wireMentionPrefixRe.FindString(text[start:])) > idx
}

// MentionsForEdit is the inverse of TranslateMentionsForSend, for
// seeding the box with a sent message's text: it rewrites each mention
// token as the "@name" / "#name" a person would type. A token is only
// rewritten when TranslateMentionsForSend turns the rewritten text back
// into the same mention; an ID the box doesn't know, a name two users
// share, a name another mention wins, or a name glued to the text after
// it stays in wire form, which Slack still accepts.
func (m *Model) MentionsForEdit(text string) string {
	locs := wireMentionRe.FindAllStringSubmatchIndex(text, -1)
	if len(locs) == 0 {
		return text
	}
	entries := m.sendMentions()
	userNames := make(map[string]string, len(m.reverseNames))
	for name, id := range m.reverseNames {
		userNames[id] = name
	}
	channelNames := make(map[string]string, len(m.reverseChannels))
	for name, id := range m.reverseChannels {
		channelNames[id] = name
	}

	var b strings.Builder
	last := 0
	for _, loc := range locs {
		group := func(i int) string {
			if loc[2*i] < 0 {
				return ""
			}
			return text[loc[2*i]:loc[2*i+1]]
		}
		var typed, want string
		switch {
		case group(1) != "":
			if name := userNames[group(1)]; name != "" && !m.sharesName(group(1), name) {
				typed, want = "@"+name, "<@"+group(1)+">"
			}
		case group(2) != "":
			id, name := group(2), group(3)
			if m.reverseChannels[name] != id {
				name = channelNames[id]
			}
			if name != "" {
				typed, want = "#"+name, "<#"+id+"|"+name+">"
			}
		case group(4) != "":
			typed, want = "@"+group(4), "<!"+group(4)+">"
		case group(5) != "":
			if handle := m.userGroups[group(5)]; handle != "" {
				typed, want = "@"+handle, "<!subteam^"+group(5)+"|@"+handle+">"
			}
		}
		if typed == "" || !translatesTo(entries, typed+text[loc[1]:], want) {
			continue
		}
		b.WriteString(text[last:loc[0]])
		b.WriteString(typed)
		last = loc[1]
	}
	b.WriteString(text[last:])
	return b.String()
}

// translatesTo reports whether TranslateMentionsForSend, given the
// entries from sendMentions, rewrites the mention at the start of s as
// want: the first entry whose needle starts s at a word boundary is the
// one it applies there.
func translatesTo(entries []sendMention, s, want string) bool {
	for _, e := range entries {
		needle := string(e.trigger) + e.name
		if strings.HasPrefix(s, needle) && endsMention(s, len(needle)) {
			return e.replacement == want
		}
	}
	return false
}

// MentionPickerView returns the rendered mention picker dropdown, or "" if not active.
func (m Model) MentionPickerView(width int) string {
	if !m.mentionActive {
		return ""
	}
	return m.mentionPicker.View(width)
}

// SetEmojiEntries provides the searchable emoji list (built-ins + workspace
// customs). Safe to call any time, including while the picker is visible.
func (m *Model) SetEmojiEntries(entries []emoji.EmojiEntry) {
	m.emojiPicker.SetEntries(entries)
	m.dirty()
}

// SetEmojiContext forwards the emoji-image rendering context to the
// underlying autocomplete picker. Called from App at startup and
// whenever the customs map changes.
func (m *Model) SetEmojiContext(ctx emojipicker.EmojiContext) {
	m.emojiPicker.SetEmojiContext(ctx)
}

// SetEmojiFrecency forwards the user's emoji history to the underlying
// autocomplete picker, which lists frecent matches first.
func (m *Model) SetEmojiFrecency(f emoji.Frecency) {
	m.emojiPicker.SetFrecency(f)
	m.dirty()
}

// SetEmojiCustoms forwards the workspace customs map to the underlying
// autocomplete picker so URL lookup at View() time can resolve custom
// emoji names. Called from App.SetCustomEmoji when CustomEmojisLoadedMsg
// arrives.
func (m *Model) SetEmojiCustoms(customs map[string]string) {
	m.emojiPicker.SetEmojiCustoms(customs)
}

// IsEmojiActive returns whether the emoji picker is currently showing.
func (m Model) IsEmojiActive() bool { return m.emojiActive }

// EmojiPopupRows returns how many result rows the open emoji popup
// draws. 0 when it is closed.
func (m Model) EmojiPopupRows() int {
	if !m.emojiActive {
		return 0
	}
	return min(emojipicker.MaxVisible, len(m.emojiPicker.Filtered()))
}

// ClickEmojiRow inserts the emoji on the popup's content row (0 is the
// first result below the popup border) and closes the picker.
func (m *Model) ClickEmojiRow(row int) bool {
	if !m.emojiActive || !m.emojiPicker.SelectRow(row) {
		return false
	}
	entry, ok := m.emojiPicker.SelectedEntry()
	if !ok {
		return false
	}
	m.insertEmoji(entry.Name)
	m.emojiActive = false
	m.emojiPicker.Close()
	m.autoGrow()
	return true
}

// ScrollEmojiPopup moves the emoji highlight one row, for a wheel notch
// over the popup.
func (m *Model) ScrollEmojiPopup(up bool) bool {
	if !m.emojiActive {
		return false
	}
	if up {
		m.emojiPicker.MoveUp()
	} else {
		m.emojiPicker.MoveDown()
	}
	return true
}

// CloseEmoji dismisses the emoji picker without selecting.
func (m *Model) CloseEmoji() {
	m.emojiActive = false
	m.emojiPicker.Close()
	m.dirty()
}

// EmojiPickerView returns the rendered emoji picker dropdown, or "" if not active.
func (m Model) EmojiPickerView(width int) string {
	if !m.emojiActive {
		return ""
	}
	return m.emojiPicker.View(width)
}

// emojiQueryChar reports whether r is a valid character inside an emoji
// shortcode query (the run of chars after ':' the user is currently typing).
// Mirrors the character set kyokomi recognizes in shortcodes.
func emojiQueryChar(r byte) bool {
	switch {
	case r >= 'a' && r <= 'z':
		return true
	case r >= 'A' && r <= 'Z':
		return true
	case r >= '0' && r <= '9':
		return true
	case r == '_' || r == '+' || r == '-':
		return true
	}
	return false
}

// maybeOpenEmojiPicker scans backward from the cursor to find an emoji
// trigger of the form `:xy` (at start-of-line or after whitespace, with
// at least 2 valid query characters and no closing ':' yet). Opens the
// picker if the threshold is met; updates the query if already open.
func (m *Model) maybeOpenEmojiPicker() {
	val := m.input.Value()
	pos := m.cursorPosition()
	if pos > len(val) {
		pos = len(val)
	}

	// Walk backward from the cursor over query chars to find the trigger ':'.
	i := pos
	for i > 0 && emojiQueryChar(val[i-1]) {
		i--
	}
	// Now val[i:pos] is the candidate query. We need val[i-1] == ':' and
	// either i-1 == 0 or val[i-2] is whitespace.
	if i == 0 || val[i-1] != ':' {
		// No trigger; if we had one open, close it (cursor moved off).
		if m.emojiActive {
			m.emojiActive = false
			m.emojiPicker.Close()
		}
		return
	}
	if i-1 != 0 {
		prev := val[i-2]
		if prev != ' ' && prev != '\t' && prev != '\n' {
			if m.emojiActive {
				m.emojiActive = false
				m.emojiPicker.Close()
			}
			return
		}
	}
	query := val[i:pos]
	if len(query) < 2 {
		// Below threshold; close if open.
		if m.emojiActive {
			m.emojiActive = false
			m.emojiPicker.Close()
		}
		return
	}

	if !m.emojiActive {
		m.emojiActive = true
		m.emojiStartCol = i // first char AFTER the trigger ':'
		m.emojiPicker.Open(query)
	} else {
		m.emojiPicker.SetQuery(query)
	}
}

// handleEmojiKey processes key events when the emoji picker is active.
// Mirrors handleMentionKey.
func (m Model) handleEmojiKey(msg tea.KeyMsg) (Model, tea.Cmd) {
	k := msg.Key()
	switch {
	case k.Code == tea.KeyUp || (k.Code == 'p' && isCtrl(k.Mod)):
		m.emojiPicker.MoveUp()
		return m, nil

	case k.Code == tea.KeyDown || (k.Code == 'n' && isCtrl(k.Mod)):
		m.emojiPicker.MoveDown()
		return m, nil

	case k.Code == tea.KeyEnter || k.Code == tea.KeyTab:
		if entry, ok := m.emojiPicker.SelectedEntry(); ok {
			m.insertEmoji(entry.Name)
		}
		m.emojiActive = false
		m.emojiPicker.Close()
		m.autoGrow()
		return m, nil

	case k.Code == tea.KeyEscape:
		m.emojiActive = false
		m.emojiPicker.Close()
		return m, nil

	case k.Code == tea.KeyBackspace:
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		m.maybeOpenEmojiPicker()
		m.autoGrow()
		return m, cmd

	case len(k.Text) > 0:
		// If the user types a non-query char (space, ':', punctuation), let
		// the textarea record it, then close the picker.
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		// A single rune in k.Text — check the first byte for ASCII set.
		ch := k.Text[0]
		if !emojiQueryChar(ch) {
			m.emojiActive = false
			m.emojiPicker.Close()
		} else {
			m.maybeOpenEmojiPicker()
		}
		m.autoGrow()
		return m, cmd

	default:
		m.emojiActive = false
		m.emojiPicker.Close()
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		m.autoGrow()
		return m, cmd
	}
}

// insertEmoji replaces the in-progress :query (the bytes from the trigger
// ':' through the cursor) with `:name: ` (note the trailing space, so the
// user can continue typing without manually inserting one).
func (m *Model) insertEmoji(name string) {
	val := m.input.Value()
	pos := m.cursorPosition()
	colonPos := m.emojiStartCol - 1 // byte offset of the trigger ':'
	if colonPos < 0 {
		colonPos = 0
	}
	if pos > len(val) {
		pos = len(val)
	}
	before := val[:colonPos]
	after := ""
	if pos < len(val) {
		after = val[pos:]
	}
	inserted := ":" + name + ": "
	m.input.SetValue(before + inserted + after)
	// SetValue parks the cursor at the end of the whole draft.
	m.setInputCursor(len(before) + len(inserted))
}

// formatChipSize formats a byte count as "12 KB", "3.4 MB", or "<1 KB".
func formatChipSize(size int64) string {
	const kb = 1024
	const mb = 1024 * kb
	switch {
	case size >= mb:
		return fmt.Sprintf("%.1f MB", float64(size)/float64(mb))
	case size >= kb:
		return fmt.Sprintf("%d KB", size/kb)
	default:
		return "<1 KB"
	}
}

// renderChips returns the rendered chip row for current pending
// attachments, or "" if there are none. Width is the available
// horizontal space; chip-row content is constrained via MaxWidth so
// long chip rows wrap rather than extending past the compose box.
//
// While uploading, chips render in muted color so the user can see
// they're in flight.
func (m Model) renderChips(width int) string {
	return renderChips(m.pending, m.uploading, width)
}

func renderChips(pending []core.PendingAttachment, muted bool, width int) string {
	if len(pending) == 0 {
		return ""
	}
	bg := styles.SurfaceDark
	fg := styles.TextPrimary
	if muted {
		fg = styles.TextMuted
	}

	chipStyle := lipgloss.NewStyle().
		Background(bg).
		Foreground(fg).
		Padding(0, 1).
		MarginRight(1)

	const maxNameLen = 32
	var rendered []string
	for _, p := range pending {
		name := p.Filename
		runes := []rune(name)
		if len(runes) > maxNameLen {
			name = string(runes[:maxNameLen-1]) + "…"
		}
		label := fmt.Sprintf("📎 %s %s", name, formatChipSize(p.Size))
		rendered = append(rendered, chipStyle.Render(label))
	}

	row := lipgloss.JoinHorizontal(lipgloss.Top, rendered...)
	return lipgloss.NewStyle().MaxWidth(width).Render(row)
}

// chipKey identifies what renderChips draws for pending, so a cached
// render is dropped when an attachment is swapped for another.
func chipKey(pending []core.PendingAttachment) string {
	var b strings.Builder
	for _, p := range pending {
		fmt.Fprintf(&b, "%d:%s\x00", p.Size, p.Filename)
	}
	return b.String()
}

// renderBroadcastHint returns the "also send to channel" indicator
// shown under the input while the broadcast toggle is on, or "" when
// it is off. innerBG must match the background used by the input box
// so the hint row reads as part of the compose area.
func (m Model) renderBroadcastHint(width int, innerBG color.Color) string {
	if !m.broadcast {
		return ""
	}
	return lipgloss.NewStyle().
		Foreground(styles.Accent).
		Background(innerBG).
		Width(width).
		Render(fmt.Sprintf("↪ also send to #%s  (ctrl+o to cancel)", m.channelName))
}

// composeInnerWidth is the content width of a composer of the given
// width: ComposeBox has BorderLeft(1) + Padding(1,1,1,1), 3 columns.
func composeInnerWidth(width int) int {
	return max(width-3, 1)
}

// composeFrame draws a composer's body in its box, under its chips.
// lipgloss Width includes padding but excludes the border, so the box
// is (width-1) + 1 = width wide.
func composeFrame(style lipgloss.Style, width int, body, chips string) string {
	box := style.Width(width - 1).Render(body)
	if chips == "" {
		return box
	}
	return lipgloss.JoinVertical(lipgloss.Left, chips, box)
}

func (m Model) View(width int, focused bool) string {
	innerWidth := composeInnerWidth(width)

	// Insert mode paints the box with InsertFill: the selected-message
	// gray, or colors.compose_insert_bg when a theme sets it.
	style := styles.ComposeBox
	innerBG := styles.SurfaceDark
	if focused {
		innerBG = styles.InsertFill()
		style = style.
			BorderForeground(styles.SelectionBorderColor(true)).
			BorderBackground(innerBG).
			Background(innerBG)
	}
	// The copy's textarea, so a focused render fills the glyphs too.
	// The caller's model keeps the SurfaceDark styles.
	m.setInputBackground(innerBG)

	// The textarea's Inline(true) styles only paint behind text; this
	// wrapper fills the rest of the row with the same background.

	var content string
	// If empty and unfocused, render placeholder manually with correct background.
	// When focused, show an empty compose box with cursor (no placeholder).
	if m.input.Value() == "" && !focused {
		content = lipgloss.NewStyle().
			Foreground(styles.TextMuted).
			Background(innerBG).
			Width(innerWidth).
			Render(m.input.Placeholder)
	} else {
		// Wrap textarea output with the box fill. The textarea's internal
		// styles use Inline(true), which only covers text, not the full line.
		content = lipgloss.NewStyle().
			Background(innerBG).
			Foreground(styles.TextPrimary).
			Width(innerWidth).
			Render(m.drawSpelling(m.input.View(), innerBG, focused))
	}

	if hint := m.renderBroadcastHint(innerWidth, innerBG); hint != "" {
		content = content + "\n" + hint
	}
	return composeFrame(style, width, content, m.renderChips(width))
}
