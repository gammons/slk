// Package itemlist draws selectable rows in a centered dialog.
package itemlist

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/muesli/reflow/truncate"

	"github.com/gammons/slk/internal/bubbles/chrome"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/overlay"
	"github.com/gammons/slk/internal/ui/styles"
)

// Row is one item as the dialog draws it.
type Row struct {
	ID          string // stable item ID for consumers that cache row content
	Destination string // "#general", "#general › thread", "alice"
	Age         string // "5m ago", "3h ago", "8d ago"
	Marker      string // optional status: "scheduled …", "2 files", "Completed"
	Preview     string // one line of item text
}

// Action is what a key asked of the highlighted row.
type Action int

const (
	None Action = iota
	Jump
	Delete
)

// Model is the dialog.
type Model struct {
	rows     []Row
	selected int
	visible  bool
	title    string
	empty    string
	footer   string
}

var _ interface {
	chrome.Dialog
	chrome.Boxed
	chrome.Clickable
} = (*Model)(nil)

func New(title, empty, footer string) Model {
	return Model{title: title, empty: empty, footer: footer}
}

// SetEmpty sets the body notice shown while there are no rows.
func (m *Model) SetEmpty(text string) { m.empty = text }

// SetRows replaces the rows and clamps the selection.
func (m *Model) SetRows(rows []Row) {
	m.rows = rows
	m.selected = max(min(m.selected, len(rows)-1), 0)
}

// Selected returns the highlighted row's index, if there is a row.
func (m Model) Selected() (int, bool) { return m.selected, len(m.rows) > 0 }

// Select highlights the given row if it exists.
func (m *Model) Select(i int) {
	if i >= 0 && i < len(m.rows) {
		m.selected = i
	}
}

// Open shows the dialog with the first row selected.
func (m *Model) Open() {
	m.visible = true
	m.selected = 0
}

func (m *Model) Close() { m.visible = false }

func (m Model) IsVisible() bool { return m.visible }

// HandleKey moves the selection or reports an action on the highlighted
// row with its index. Esc closes.
func (m *Model) HandleKey(keyStr string) (Action, int) {
	switch keyStr {
	case "esc":
		m.Close()
	case "down", "j", "ctrl+n":
		if m.selected < len(m.rows)-1 {
			m.selected++
		}
	case "up", "k", "ctrl+p":
		if m.selected > 0 {
			m.selected--
		}
	case "enter":
		if _, ok := m.Selected(); ok {
			return Jump, m.selected
		}
	case "d", "delete", "backspace":
		if _, ok := m.Selected(); ok {
			return Delete, m.selected
		}
	}
	return None, 0
}

const (
	maxVisibleRows = 10
	boxChromeRows  = 6
)

func boxWidth(termWidth int) int { return max(min(termWidth*2/3, 100), 30) }

// Row actions should not be advertised while the list is empty.
func (m Model) hasFooter() bool { return m.footer != "" && len(m.rows) > 0 }

func (m Model) chromeRows() int {
	if m.hasFooter() {
		return boxChromeRows + 2 // separator and footer
	}
	return boxChromeRows
}

func (m Model) listRows(termHeight int) int {
	return max(min(maxVisibleRows, termHeight-m.chromeRows()), 1)
}

// listTopOffset is the box-local row of the first list row.
func listTopOffset() int { return chrome.BodyTop(messages.ChromeStyles(), false) }

// BoxSize returns the outer size of the rendered box.
func (m *Model) BoxSize(termWidth, termHeight int) (int, int) {
	start, end := chrome.Window(m.selected, len(m.rows), m.listRows(termHeight))
	return boxWidth(termWidth), max(end-start, 1) + m.chromeRows()
}

// ClickRow moves the selection to the list row at box-local localY (0 is
// the top border) and reports whether a row was there.
func (m *Model) ClickRow(termWidth, termHeight, localY int) bool {
	row := localY - listTopOffset()
	if row < 0 {
		return false
	}
	start, end := chrome.Window(m.selected, len(m.rows), m.listRows(termHeight))
	if row >= end-start {
		return false
	}
	m.selected = start + row
	return true
}

// View renders the box alone (tests).
func (m Model) View(termWidth, termHeight int) string { return m.renderBox(termWidth, termHeight) }

// ViewOverlay renders the box centred over a dimmed background.
func (m Model) ViewOverlay(termWidth, termHeight int, background string) string {
	if !m.visible {
		return background
	}
	return overlay.DimmedOverlay(termWidth, termHeight, background, m.renderBox(termWidth, termHeight), 0.5)
}

func (m Model) renderBox(termWidth, termHeight int) string {
	s := messages.ChromeStyles()
	width := boxWidth(termWidth)
	start, end := chrome.Window(m.selected, len(m.rows), m.listRows(termHeight))
	list := chrome.List{Start: start, End: end, Total: len(m.rows)}
	contentWidth := list.ContentWidth(width - 4)
	dest := s.Row.Foreground(styles.Accent).Bold(true)
	muted := s.Row.Foreground(styles.TextMuted)
	lines := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		r := m.rows[i]
		d, content, mu := dest, s.Row, muted
		if i == m.selected {
			d, content, mu = dest.Foreground(styles.Primary), s.RowSelected, s.RowSelected
		}
		line := d.Render(r.Destination) + content.Render("  ") + mu.Render(r.Age)
		if r.Marker != "" {
			line += content.Render("  ") + mu.Render("["+r.Marker+"]")
		}
		line += content.Render("  " + r.Preview)
		if lipgloss.Width(line) > contentWidth {
			line = truncate.StringWithTail(line, uint(contentWidth), "…")
		}
		if pad := contentWidth - lipgloss.Width(line); pad > 0 {
			line += content.Render(strings.Repeat(" ", pad))
		}
		lines = append(lines, line)
	}
	var footer string
	if m.hasFooter() {
		footer = s.Footer.Render(truncate.StringWithTail(m.footer, uint(width-4), "…"))
	}
	return chrome.Frame{
		Title:  m.title,
		Body:   list.Rows(s, m.selected, lines),
		Empty:  m.empty,
		Footer: footer,
	}.Render(s, width)
}
