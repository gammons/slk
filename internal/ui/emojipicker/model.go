package emojipicker

import (
	"io"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/gammons/slk/internal/bubbles/ansi"
	"github.com/gammons/slk/internal/bubbles/chrome"
	"github.com/gammons/slk/internal/emoji"
	imgpkg "github.com/gammons/slk/internal/image"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/styles"
)

var _ chrome.Dialog = (*Model)(nil)

// MaxVisible caps how many emoji rows are shown in the picker.
// Independent of mentionpicker.MaxVisible.
const MaxVisible = 5

// maxResults bounds the scrollable results independently of the visible rows.
const maxResults = 50

type Model struct {
	entries  []emoji.EmojiEntry
	filtered []emoji.EmojiEntry
	query    string
	selected int
	visible  bool
	emojiCtx EmojiContext
	frecency emoji.Frecency
}

// EmojiContext bundles the emoji-image rendering dependencies for
// the compose autocomplete dropdown. Mirrors the picker's version
// in shape and purpose. Customs resolves custom emoji URLs at View()
// time and tells a custom emoji from a standard one of the same name
// when ranking by frecency (the entries the dropdown searches already
// include workspace customs; see emoji.BuildEntries).
type EmojiContext struct {
	PlaceCtx emoji.PlaceContext
	Cells    int
	Customs  map[string]string
}

// SetEmojiContext configures emoji-image rendering for the autocomplete
// dropdown. Mirrors the same setter on other UI surfaces.
func (m *Model) SetEmojiContext(ctx EmojiContext) {
	if ctx.Cells != 1 && ctx.Cells != 2 {
		ctx.Cells = 2
	}
	m.emojiCtx = ctx
}

// SetEmojiCustoms updates the customs map without changing PlaceCtx
// or Cells. Called from compose.SetEmojiCustoms when the workspace's
// custom emoji list arrives via CustomEmojisLoadedMsg.
//
// Mirrors reactionpicker.Model.SetEmojiCustoms — the picker reads
// m.emojiCtx.Customs at View() time when resolving each row's URL
// (model.go:185 calls URLForShortcode(name, m.emojiCtx.Customs)).
// Without this method the dropdown's customs map stayed at its
// startup-empty value forever, so custom emoji rows fell back to
// the placeholder glyph rendering.
func (m *Model) SetEmojiCustoms(customs map[string]string) {
	m.emojiCtx.Customs = customs
}

// HandleEmojiImageReady is a no-op hook for shape parity with other
// surfaces. The dropdown has no render cache.
func (m *Model) HandleEmojiImageReady(_ string) {}

func New() Model { return Model{} }

// SetEntries replaces the full entry list. If the picker is visible, the
// filtered list and selection are recomputed against the current query.
func (m *Model) SetEntries(entries []emoji.EmojiEntry) {
	m.entries = entries
	if m.visible {
		m.filter()
	}
}

func (m *Model) Open(query string) {
	m.visible = true
	m.query = query
	m.selected = 0
	m.filter()
}

func (m *Model) Close() {
	m.visible = false
	m.query = ""
	m.selected = 0
	m.filtered = nil
}

func (m *Model) IsVisible() bool { return m.visible }

func (m *Model) SetQuery(q string) {
	m.query = q
	m.selected = 0
	m.filter()
}

func (m *Model) Query() string { return m.query }

func (m *Model) Filtered() []emoji.EmojiEntry { return m.filtered }

func (m *Model) Selected() int { return m.selected }

func (m *Model) MoveUp() {
	if m.selected > 0 {
		m.selected--
	}
}

func (m *Model) MoveDown() {
	if m.selected < len(m.filtered)-1 {
		m.selected++
	}
}

func (m Model) window() (start, end int) {
	return chrome.Window(m.selected, len(m.filtered), MaxVisible)
}

// SelectRow highlights a visible popup row, relative to the scrolled window.
func (m *Model) SelectRow(row int) bool {
	start, end := m.window()
	if row < 0 || row >= end-start {
		return false
	}
	m.selected = start + row
	return true
}

// SelectedEntry returns the currently highlighted entry. ok=false if the
// filtered list is empty.
func (m *Model) SelectedEntry() (emoji.EmojiEntry, bool) {
	if len(m.filtered) == 0 {
		return emoji.EmojiEntry{}, false
	}
	if m.selected < 0 || m.selected >= len(m.filtered) {
		return emoji.EmojiEntry{}, false
	}
	return m.filtered[m.selected], true
}

// SetFrecency sets the user's frequently/recently used emoji, which
// lead the matches for a query. If the picker is visible, the filtered
// list is recomputed.
func (m *Model) SetFrecency(f emoji.Frecency) {
	m.frecency = f
	if m.visible {
		m.filter()
	}
}

// filter matches text anywhere in the emoji name, using the same
// ranking as the reaction picker.
func (m *Model) filter() {
	m.filtered = emoji.Match(m.entries, func(e emoji.EmojiEntry) string { return e.Name }, m.query,
		emoji.MatchOptions{Substring: true, Limit: maxResults, Frecency: m.frecency, Customs: m.emojiCtx.Customs})
	if m.selected >= len(m.filtered) {
		m.selected = 0
		if len(m.filtered) > 0 {
			m.selected = len(m.filtered) - 1
		}
	}
}

func popupMarker(s chrome.Styles, selected bool, width int) string {
	switch {
	case width >= 2:
		return chrome.PopupMarker(s, selected)
	case width == 1:
		if selected {
			return s.PopupMarker.Render("▌")
		}
		return " "
	default:
		return ""
	}
}

// View renders the bordered dropdown. Returns "" when not visible OR when
// there are no matches (caller already shows the textarea below).
func (m Model) View(width int) string {
	if !m.visible || len(m.filtered) == 0 {
		return ""
	}
	s := messages.ChromeStyles()
	start, end := m.window()
	visible := m.filtered[start:end]
	// Match chrome.Popup's outer width, then measure the usable row width
	// inside its border/padding. One visible row must remain one click target.
	innerWidth := width - 2 - s.Popup.GetHorizontalFrameSize()
	if innerWidth < 0 {
		innerWidth = 0
	}

	// Compute each row's glyph-cell preview up front, gated the way
	// message text is (internal/emoji/shouldrender.go): a
	// multi-codepoint form (a skin tone, VS16, a ZWJ family) draws as
	// tofu in many terminal fonts, so resolve the base emoji's glyph
	// the way message text does (:wave_tone3: renders as :wave:) and
	// leave the cell empty when even that has no single-codepoint
	// glyph - the shortcode column says the rest. The widest of these
	// previews lines the shortcode columns up.
	previews := make([]string, len(visible))
	previewWidth := 1
	for i, e := range visible {
		preview := e.Display
		if !emoji.ShouldRenderUnicode(preview) {
			if base, ok := emoji.ShortcodeGlyph(emoji.StripSkinTone(e.Name)); ok {
				// A VS16 form's base codepoint renders where the
				// composition does not (a wcwidth terminal draws the
				// base at one cell and FE0F at zero).
				base = strings.TrimSuffix(base, "\uFE0F")
				if emoji.ShouldRenderUnicode(base) {
					preview = base
				} else {
					preview = ""
				}
			} else {
				preview = ""
			}
		}
		previews[i] = preview
		if w := lipgloss.Width(preview); w > previewWidth {
			previewWidth = w
		}
	}

	// Shrink the default 2-cell marker only when needed to keep the preview
	// on a single physical row in narrow panes.
	markerWidth := 2
	if innerWidth < markerWidth+previewWidth {
		markerWidth = innerWidth - previewWidth
		if markerWidth < 0 {
			markerWidth = 0
		}
	}

	// Image-aware emoji-as-image path: active only when the
	// process-global ImageMode is on AND a fetcher has been installed
	// via SetEmojiContext AND the image footprint fits inside the row.
	// Otherwise the legacy `e.Display` branch renders.
	cells := m.emojiCtx.Cells
	if cells <= 0 {
		cells = 2
	}
	imageOK := (emoji.ImageModeActive() || emoji.SixelInlineActive()) &&
		m.emojiCtx.PlaceCtx.Fetcher != nil &&
		cells <= innerWidth
	// Collect any kitty-upload callbacks Place produced into this
	// per-View local slice and fire them against imgpkg.KittyOutput
	// just before returning. Most are no-ops in steady state (the
	// messages-pane already uploaded via the shared Registry); the
	// dropdown still owns the fire to handle the case where it's the
	// first/only surface to reference a given emoji this session.
	var pendingFlushes []func(io.Writer) error

	rows := make([]string, 0, len(visible))
	for row, e := range visible {
		i := start + row
		nameStyle := lipgloss.NewStyle().Foreground(styles.TextPrimary)
		if i == m.selected {
			nameStyle = nameStyle.Bold(true)
		}

		var preview string
		if imageOK {
			if url, ok := emoji.URLForShortcode(e.Name, m.emojiCtx.Customs); ok {
				if placement, flush, ok := emoji.Place(m.emojiCtx.PlaceCtx, url, cells); ok && ansi.Cells(placement) <= innerWidth {
					preview = placement
					if flush != nil {
						pendingFlushes = append(pendingFlushes, flush)
					}
				}
			}
		}
		if preview == "" {
			preview = previews[row]
			if ansi.Cells(preview) > innerWidth {
				preview = ansi.Truncate(preview, innerWidth)
			}
		}

		rowPreviewCells := ansi.Cells(preview)
		rowMarkerWidth := markerWidth
		if rowMarkerWidth+rowPreviewCells > innerWidth {
			rowMarkerWidth = innerWidth - rowPreviewCells
			if rowMarkerWidth < 0 {
				rowMarkerWidth = 0
			}
		}

		// Pad preview cell so all names start at the same column.
		targetPreviewWidth := previewWidth
		if maxPreview := innerWidth - rowMarkerWidth; targetPreviewWidth > maxPreview {
			targetPreviewWidth = maxPreview
		}
		pad := targetPreviewWidth - rowPreviewCells
		if pad < 0 {
			pad = 0
		}
		preview = preview + strings.Repeat(" ", pad)

		remaining := innerWidth - rowMarkerWidth - ansi.Cells(preview)
		gap := ""
		shortcode := ""
		if remaining > 2 {
			gap = "  "
			shortcode = ansi.Truncate(":"+e.Name+":", remaining-len(gap))
		}
		row := popupMarker(s, i == m.selected, rowMarkerWidth) + preview
		if shortcode != "" {
			row += gap + nameStyle.Render(shortcode)
		}
		rows = append(rows, row)
	}

	box := chrome.Popup(s, rows, width)

	// Fire any kitty image upload callbacks the per-row Place calls
	// produced. Done here (inside View) so the autocomplete dropdown
	// owns kitty uploads independently of any other surface.
	for _, fl := range pendingFlushes {
		_ = fl(imgpkg.KittyOutput)
	}
	return box
}
