// Package cardlist draws the Threads and Drafts panes: a header, a
// wrapped body, an optional footer, and a blank line between cards.
// Scrolling, selection, and clicks use the real card heights.
package cardlist

import (
	"sort"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/muesli/reflow/truncate"

	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/styles"
)

// Item is the part of a card that decides its height. Header and footer
// text are drawn only for cards on screen.
type Item struct {
	// Key identifies the wrapped body. One entry is kept per key.
	Key string
	// Body is wrapped under the header. Empty draws no body lines.
	Body string
	// HasFooter reserves the footer line.
	HasFooter bool
}

// Model is the shared card list. The owner keeps the rows and passes
// them back through Item, Header, and Footer.
type Model struct {
	n         int
	hasFooter bool
	item      func(i int) Item
	header    func(i, contentWidth int, selected bool) string
	footer    func(i, contentWidth int, selected bool) string

	yOffset          int
	snappedSelection int
	hasSnapped       bool
	drawnWidth       int

	structure int
	content   int
	lay       layout
	wraps     map[string]wrapEntry
}

type layout struct {
	width     int
	structure int
	content   int
	starts    []int
	heights   []int
	total     int
}

type wrapEntry struct {
	body  string
	width int
	theme int64
	lines []string
}

// SetSource installs the row callbacks. hasFooter is the pre-draw click
// geometry: a footer card is header + one body line + footer, matching
// the Threads list before the first View.
func (m *Model) SetSource(n int, hasFooter bool, item func(i int) Item, header, footer func(i, contentWidth int, selected bool) string) {
	m.n = n
	m.hasFooter = hasFooter
	m.item = item
	m.header = header
	m.footer = footer
	if n == 0 {
		m.wraps = nil
		m.lay = layout{}
	}
}

// Resnap makes the next View pull the viewport onto the selection.
func (m *Model) Resnap() { m.hasSnapped = false }

// Note records the owner's structure and content generations. A change
// rebuilds card positions on the next View. Wrapped lines are reused
// when the body text, width, and theme still match.
func (m *Model) Note(structure, content int) {
	m.structure = structure
	m.content = content
}

// Offset is the viewport's first line.
func (m *Model) Offset() int { return m.yOffset }

// Start is the absolute line of card i. It is valid after View.
func (m *Model) Start(i int) int {
	if i < 0 || i >= len(m.lay.starts) {
		return 0
	}
	return m.lay.starts[i]
}

// Height is the content-line count of card i, excluding the separator.
func (m *Model) Height(i int) int {
	if i < 0 || i >= len(m.lay.heights) {
		return 0
	}
	return m.lay.heights[i]
}

// ScrollUp moves the viewport up n lines without moving the selection.
func (m *Model) ScrollUp(n, selected int) {
	if n <= 0 {
		return
	}
	m.yOffset -= n
	if m.yOffset < 0 {
		m.yOffset = 0
	}
	m.snappedSelection = selected
	m.hasSnapped = true
}

// ScrollDown moves the viewport down n lines without moving the selection.
func (m *Model) ScrollDown(n, selected int) {
	if n <= 0 {
		return
	}
	m.yOffset += n
	m.snappedSelection = selected
	m.hasSnapped = true
}

// ClickAt selects the card whose visual line contains rowY. A separator,
// a line past the last card, and a negative row miss.
func (m *Model) ClickAt(rowY int) (int, bool) {
	if rowY < 0 || m.n == 0 {
		return 0, false
	}
	abs := m.yOffset + rowY
	if m.drawnWidth < 1 {
		return m.undrawnAt(abs)
	}
	lay := m.ensure(m.drawnWidth)
	return lay.indexAt(abs)
}

func (m *Model) undrawnAt(abs int) (int, bool) {
	if abs < 0 {
		return 0, false
	}
	content := 2 // header + one body line
	if m.hasFooter {
		content = 3
	}
	stride := content + 1
	if abs%stride >= content {
		return 0, false
	}
	idx := abs / stride
	if idx >= m.n {
		return 0, false
	}
	return idx, true
}

func (l layout) indexAt(line int) (int, bool) {
	if line < 0 || line >= l.total || len(l.starts) == 0 {
		return 0, false
	}
	i := sort.Search(len(l.starts), func(i int) bool { return l.starts[i] > line }) - 1
	if i < 0 || line >= l.starts[i]+l.heights[i] {
		return 0, false
	}
	return i, true
}

// View renders height lines of width columns. selected and focused
// choose the highlighted card.
func (m *Model) View(height, width, selected int, focused bool) string {
	if width < 1 {
		width = 1
	}
	if height < 1 {
		height = 1
	}
	m.drawnWidth = width
	if m.n == 0 || m.item == nil {
		return ""
	}
	lay := m.prepare(width)
	m.place(height, lay, selected)
	end := m.yOffset + height
	if end > lay.total {
		end = lay.total
	}
	visible := m.renderSpan(lay, m.yOffset, end, width, selected, focused)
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

// Reference renders every card, then slices the viewport. It is the
// unwindowed twin of View: same lines, same offset.
func (m *Model) Reference(height, width, selected int, focused bool) string {
	if width < 1 {
		width = 1
	}
	if height < 1 {
		height = 1
	}
	m.drawnWidth = width
	lay := m.prepare(width)
	lines := m.renderSpan(lay, 0, lay.total, width, selected, focused)
	m.place(height, lay, selected)
	end := m.yOffset + height
	if end > len(lines) {
		end = len(lines)
	}
	if m.yOffset > len(lines) {
		m.yOffset = len(lines)
	}
	visible := append([]string(nil), lines[m.yOffset:end]...)
	for len(visible) < height {
		visible = append(visible, blankLine(width))
	}
	return strings.Join(visible, "\n")
}

func (m *Model) prepare(width int) layout {
	prevW, prevH := m.lay.width, m.lay.heights
	lay := m.ensure(width)
	if prevW > 0 && (prevW != width || !sameInts(prevH, lay.heights)) {
		m.hasSnapped = false
	}
	return lay
}

func sameInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (m *Model) ensure(width int) layout {
	if m.lay.width == width && m.lay.structure == m.structure && m.lay.content == m.content && m.lay.starts != nil {
		return m.lay
	}
	n := m.n
	starts := make([]int, n)
	heights := make([]int, n)
	live := make(map[string]struct{}, n)
	cw := contentWidth(width)
	total := 0
	for i := 0; i < n; i++ {
		starts[i] = total
		it := m.item(i)
		if it.Key != "" {
			live[it.Key] = struct{}{}
		}
		body := m.wrapped(it, cw)
		h := 1 + len(body)
		if it.HasFooter {
			h++
		}
		heights[i] = h
		total += h
		if i+1 < n {
			total++
		}
	}
	for key := range m.wraps {
		if _, ok := live[key]; !ok {
			delete(m.wraps, key)
		}
	}
	m.lay = layout{
		width: width, structure: m.structure, content: m.content,
		starts: starts, heights: heights, total: total,
	}
	return m.lay
}

func (m *Model) place(height int, lay layout, selected int) {
	if !m.hasSnapped || m.snappedSelection != selected {
		m.snap(height, lay, selected)
		m.snappedSelection = selected
		m.hasSnapped = true
	}
	maxOff := lay.total - height
	if maxOff < 0 {
		maxOff = 0
	}
	if m.yOffset > maxOff {
		m.yOffset = maxOff
	}
	if m.yOffset < 0 {
		m.yOffset = 0
	}
}

func (m *Model) snap(height int, lay layout, selected int) {
	if len(lay.starts) == 0 || selected < 0 || selected >= len(lay.starts) {
		m.yOffset = 0
		return
	}
	start := lay.starts[selected]
	end := start + lay.heights[selected]
	if end > m.yOffset+height {
		m.yOffset = end - height
	}
	if start < m.yOffset {
		m.yOffset = start
	}
	if m.yOffset < 0 {
		m.yOffset = 0
	}
	maxOff := lay.total - height
	if maxOff < 0 {
		maxOff = 0
	}
	if m.yOffset > maxOff {
		m.yOffset = maxOff
	}
}

func (m *Model) renderSpan(lay layout, start, end, width, selected int, focused bool) []string {
	if end <= start || len(lay.starts) == 0 {
		return nil
	}
	i := sort.Search(len(lay.starts), func(i int) bool {
		cardEnd := lay.starts[i] + lay.heights[i]
		if i+1 < len(lay.starts) {
			cardEnd++
		}
		return cardEnd > start
	})
	out := make([]string, 0, end-start)
	var separator string
	for ; i < m.n && i < len(lay.starts); i++ {
		base := lay.starts[i]
		if base >= end {
			break
		}
		for j, line := range m.renderItem(i, width, i == selected, focused) {
			if abs := base + j; abs >= start && abs < end {
				out = append(out, line)
			}
		}
		if i+1 < m.n {
			if sep := base + lay.heights[i]; sep >= start && sep < end {
				if separator == "" {
					separator = blankLine(width)
				}
				out = append(out, separator)
			}
		}
	}
	return out
}

func (m *Model) renderItem(i, width int, selected, focused bool) []string {
	cw := contentWidth(width)
	it := m.item(i)
	header := ""
	if m.header != nil {
		header = m.header(i, cw, selected)
	}
	footer := ""
	if it.HasFooter && m.footer != nil {
		footer = m.footer(i, cw, selected)
	}
	return paint(header, m.wrapped(it, cw), footer, width, selected, focused)
}

func (m *Model) wrapped(it Item, cw int) []string {
	if it.Body == "" {
		return nil
	}
	theme := styles.Version()
	if e, ok := m.wraps[it.Key]; ok && e.body == it.Body && e.width == cw && e.theme == theme {
		return e.lines
	}
	lines := messages.WrapQuoted(it.Body, cw, messages.QuotedPreviewLines)
	for i, line := range lines {
		lines[i] = clip(line, cw)
	}
	if m.wraps == nil {
		m.wraps = make(map[string]wrapEntry)
	}
	m.wraps[it.Key] = wrapEntry{body: it.Body, width: cw, theme: theme, lines: lines}
	return lines
}

// Paint draws one card. body is the text to wrap, not yet indented.
// An empty footer omits that line. Tests and the list both use it.
func Paint(header, body, footer string, width int, selected, focused bool) []string {
	cw := contentWidth(width)
	var bodyLines []string
	if body != "" {
		bodyLines = messages.WrapQuoted(body, cw, messages.QuotedPreviewLines)
		for i, line := range bodyLines {
			bodyLines[i] = clip(line, cw)
		}
	}
	return paint(clip(header, cw), bodyLines, clip(footer, cw), width, selected, focused)
}

func paint(header string, body []string, footer string, width int, selected, focused bool) []string {
	cw := contentWidth(width)
	header = clip(header, cw)
	if footer != "" {
		footer = clip(footer, cw)
	}
	border := borderInvisStyle()
	fill := borderFillStyle().Width(cw)
	if selected {
		border = borderSelectStyle(focused)
		fill = lipgloss.NewStyle().
			Background(styles.SelectionTintColor(focused)).
			Width(cw)
	}
	if selected && styles.TransparentBackground() {
		tint := messages.SelectionTintBgANSI(focused)
		header = messages.ReapplyBgAfterResets(header, tint)
		tinted := make([]string, len(body))
		for i, line := range body {
			tinted[i] = messages.RepaintBgToSelectionTint(line, focused)
		}
		body = tinted
	}
	out := make([]string, 0, 2+len(body))
	out = append(out, border.Render(fill.Render(header)))
	for _, line := range body {
		out = append(out, border.Render(fill.Render(line)))
	}
	if footer != "" {
		out = append(out, border.Render(fill.Foreground(styles.TextMuted).Render(footer)))
	}
	return out
}

func contentWidth(width int) int {
	if w := width - 1; w > 0 {
		return w
	}
	return 1
}

func blankLine(width int) string {
	return lipgloss.NewStyle().Width(width).Render("")
}

func clip(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= width {
		return s
	}
	return truncate.StringWithTail(s, uint(width), "…")
}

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
