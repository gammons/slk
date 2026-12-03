// Package draftsview is the Drafts panel: the active workspace's Slack
// drafts, one row each, in the order the :drafts dialog shows them.
//
// It is presentation only. The App builds the rows (the same ones the
// dialog draws) and reads Selected when the user opens or deletes one.
// Navigation matches the Threads view: j/k move the selection, paging
// and the wheel scroll, and the selected row carries the ▌ bar. A
// preview that fits stays on the header line. A longer one wraps under
// it, up to messages.QuotedPreviewLines lines, indented together.
package draftsview

import (
	"slices"
	"sort"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/muesli/reflow/truncate"

	"github.com/gammons/slk/internal/ui/draftlist"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/styles"
)

// rowLayout is the line geometry of the current rows at one width.
// starts[i] is the absolute line of row i. heights[i] is that row's
// line count: one when the preview fits beside the header, otherwise
// the header plus up to messages.QuotedPreviewLines preview lines.
type rowLayout struct {
	width   int
	gen     int
	starts  []int
	heights []int
	total   int
}

func mutedStyle() lipgloss.Style {
	return lipgloss.NewStyle().Foreground(styles.TextMuted)
}

// thickLeftBorder is the messages/threadsview selection bar.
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

// Model is the drafts list.
type Model struct {
	rows     []draftlist.Row
	selected int
	yOffset  int
	focused  bool

	snappedSelection int
	hasSnapped       bool

	// laid is the wrapped line geometry. It is stale when gen !=
	// layoutGen. drawnWidth is the width of the last View; ClickAt
	// maps a click through it. Zero until the first View, and then
	// each row is one line, which is what a short preview draws.
	laid       rowLayout
	layoutGen  int
	drawnWidth int

	version int64
}

// New returns an empty list.
func New() Model { return Model{} }

// Version increments when View could change.
func (m *Model) Version() int64 { return m.version }

func (m *Model) dirty() { m.version++ }

func (m *Model) invalidateLayout() { m.layoutGen++ }

// SetFocused records whether the panel has keyboard focus, so the
// selection bar dims when it does not.
func (m *Model) SetFocused(f bool) {
	if m.focused != f {
		m.focused = f
		m.dirty()
	}
}

// SetRows replaces the rows. The selection stays on the same index,
// clamped into the new list.
func (m *Model) SetRows(rows []draftlist.Row) {
	if slices.Equal(m.rows, rows) {
		return
	}
	m.rows = rows
	if m.selected > len(rows)-1 {
		m.selected = max(len(rows)-1, 0)
	}
	m.hasSnapped = false
	m.invalidateLayout()
	m.dirty()
}

// Selected is the highlighted row's index. ok is false when the list
// is empty.
func (m *Model) Selected() (int, bool) {
	if len(m.rows) == 0 || m.selected < 0 || m.selected >= len(m.rows) {
		return 0, false
	}
	return m.selected, true
}

// MoveDown moves the selection down one row.
func (m *Model) MoveDown() {
	if m.selected < len(m.rows)-1 {
		m.selected++
		m.dirty()
	}
}

// MoveUp moves the selection up one row.
func (m *Model) MoveUp() {
	if m.selected > 0 {
		m.selected--
		m.dirty()
	}
}

// GoToTop selects the first row.
func (m *Model) GoToTop() {
	if m.selected != 0 {
		m.selected = 0
		m.dirty()
	}
}

// GoToBottom selects the last row.
func (m *Model) GoToBottom() {
	if n := len(m.rows); n > 0 && m.selected != n-1 {
		m.selected = n - 1
		m.dirty()
	}
}

// ScrollUp moves the viewport up without moving the selection.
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

// ScrollDown moves the viewport down without moving the selection.
func (m *Model) ScrollDown(n int) {
	if n <= 0 {
		return
	}
	m.yOffset += n
	m.snappedSelection = m.selected
	m.hasSnapped = true
	m.dirty()
}

// ClickAt selects the row whose visual line contains rowY. False when
// the click is above the list or past the last row. Before the first
// View every row is one line. After that, a wrapped preview occupies
// the lines laid out for drawnWidth.
func (m *Model) ClickAt(rowY int) bool {
	if rowY < 0 || len(m.rows) == 0 {
		return false
	}
	abs := m.yOffset + rowY
	var idx int
	var hit bool
	if m.drawnWidth < 1 {
		idx = abs
		hit = idx >= 0 && idx < len(m.rows)
	} else {
		idx, hit = m.ensureLayout(m.drawnWidth).indexAt(abs)
	}
	if !hit {
		return false
	}
	if m.selected != idx {
		m.selected = idx
		m.dirty()
	}
	return true
}

func (l rowLayout) indexAt(line int) (int, bool) {
	if line < 0 || line >= l.total || len(l.starts) == 0 {
		return 0, false
	}
	i := sort.Search(len(l.starts), func(i int) bool { return l.starts[i] > line }) - 1
	if i < 0 || line >= l.starts[i]+l.heights[i] {
		return 0, false
	}
	return i, true
}

// View renders height lines of width columns. An empty list is the
// centred "no drafts" line, the same shape as the Threads view's
// "no threads".
func (m *Model) View(height, width int) string {
	if width < 1 {
		width = 1
	}
	if height < 1 {
		height = 1
	}
	m.drawnWidth = width
	if len(m.rows) == 0 {
		return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, mutedStyle().Render("no drafts"))
	}
	lay := m.prepareLayout(width)
	m.placeViewport(height, lay)
	end := m.yOffset + height
	if end > lay.total {
		end = lay.total
	}
	lines := m.renderLines(lay, m.yOffset, end, width)
	filler := lipgloss.NewStyle().Width(width).Background(styles.Background).Render("")
	for len(lines) < height {
		lines = append(lines, filler)
	}
	return strings.Join(lines, "\n")
}

// prepareLayout rebuilds the wrapped geometry when the width or the
// rows changed. A width change, or a height change at the same width,
// drops the snap so the selected row stays on screen. The first layout
// does not, so a scroll before the first View keeps its offset.
func (m *Model) prepareLayout(width int) rowLayout {
	prevW, prevH := m.laid.width, m.laid.heights
	lay := m.ensureLayout(width)
	if prevW > 0 && (prevW != width || !slices.Equal(prevH, lay.heights)) {
		m.hasSnapped = false
	}
	return lay
}

func (m *Model) ensureLayout(width int) rowLayout {
	if m.laid.width == width && m.laid.gen == m.layoutGen && m.laid.starts != nil {
		return m.laid
	}
	n := len(m.rows)
	starts := make([]int, n)
	heights := make([]int, n)
	cw := max(width-1, 1)
	total := 0
	for i, r := range m.rows {
		starts[i] = total
		heights[i] = len(m.rowContent(r, cw, false))
		total += heights[i]
	}
	m.laid = rowLayout{width: width, gen: m.layoutGen, starts: starts, heights: heights, total: total}
	return m.laid
}

func (m *Model) placeViewport(height int, lay rowLayout) {
	if !m.hasSnapped || m.snappedSelection != m.selected {
		m.snapToSelected(height, lay)
		m.snappedSelection = m.selected
		m.hasSnapped = true
	}
	if maxOff := lay.total - height; m.yOffset > maxOff {
		m.yOffset = max(maxOff, 0)
	}
	if m.yOffset < 0 {
		m.yOffset = 0
	}
}

// snapToSelected pulls yOffset so the selected row is inside the
// viewport. A row taller than height pins its top to the viewport top.
func (m *Model) snapToSelected(height int, lay rowLayout) {
	if len(lay.starts) == 0 || m.selected < 0 || m.selected >= len(lay.starts) {
		m.yOffset = 0
		return
	}
	start := lay.starts[m.selected]
	end := start + lay.heights[m.selected]
	if end > m.yOffset+height {
		m.yOffset = end - height
	}
	if start < m.yOffset {
		m.yOffset = start
	}
	if m.yOffset < 0 {
		m.yOffset = 0
	}
	if maxOff := lay.total - height; m.yOffset > maxOff {
		m.yOffset = max(maxOff, 0)
	}
}

func (m *Model) renderLines(lay rowLayout, start, end, width int) []string {
	if end <= start || len(lay.starts) == 0 {
		return nil
	}
	i := sort.Search(len(lay.starts), func(i int) bool {
		return lay.starts[i]+lay.heights[i] > start
	})
	out := make([]string, 0, end-start)
	for ; i < len(m.rows) && i < len(lay.starts); i++ {
		base := lay.starts[i]
		if base >= end {
			break
		}
		for j, line := range m.renderRow(m.rows[i], width, i == m.selected) {
			if abs := base + j; abs >= start && abs < end {
				out = append(out, line)
			}
		}
	}
	return out
}

func (m *Model) renderRow(r draftlist.Row, width int, selected bool) []string {
	contentWidth := max(width-1, 1)
	texts := m.rowContent(r, contentWidth, selected)
	border := borderInvisStyle()
	fill := borderFillStyle().Width(contentWidth)
	if selected {
		border = borderSelectStyle(m.focused)
		fill = lipgloss.NewStyle().Background(styles.SelectionTintColor(m.focused)).Width(contentWidth)
	}
	out := make([]string, len(texts))
	for i, line := range texts {
		line = clipToWidth(line, contentWidth)
		if selected && styles.TransparentBackground() {
			line = messages.RepaintBgToSelectionTint(line, m.focused)
		}
		out[i] = border.Render(fill.Render(line))
	}
	return out
}

// rowContent is the text lines of one draft. A preview that fits on the
// header line stays there, so a short draft looks the way it did when
// every row was one line. A longer preview wraps under the header, each
// line indented the same way as a thread preview. Selection changes
// colour, not the line count.
func (m *Model) rowContent(r draftlist.Row, contentWidth int, selected bool) []string {
	dest := lipgloss.NewStyle().Foreground(styles.Primary).Bold(true)
	muted := lipgloss.NewStyle().Foreground(styles.TextMuted)
	plain := lipgloss.NewStyle()
	if selected {
		dest = dest.Foreground(styles.Accent)
	}
	header := dest.Render(r.Destination) + plain.Render("  ") + muted.Render(r.Age)
	if r.Marker != "" {
		header += plain.Render("  ") + muted.Render("["+r.Marker+"]")
	}
	preview := strings.ReplaceAll(r.Preview, "\n", " ")
	if preview == "" {
		return []string{clipToWidth(header, contentWidth)}
	}
	one := header + plain.Render("  "+preview)
	if lipgloss.Width(one) <= contentWidth {
		return []string{one}
	}
	lines := make([]string, 0, 1+messages.QuotedPreviewLines)
	lines = append(lines, clipToWidth(header, contentWidth))
	lines = append(lines, messages.WrapQuoted(preview, contentWidth, messages.QuotedPreviewLines)...)
	return lines
}

func clipToWidth(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= width {
		return s
	}
	return truncate.StringWithTail(s, uint(width), "…")
}
