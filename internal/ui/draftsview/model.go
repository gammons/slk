// Package draftsview is the Drafts panel: the active workspace's Slack
// drafts, one card each, drawn by the same card list as Threads.
//
// It is presentation only. The App builds the rows (the same ones the
// dialog draws) and reads Selected when the user opens or deletes one.
// A card is a header (recipient, relative time, optional marker), the
// wrapped draft text, and a blank line before the next card.
package draftsview

import (
	"slices"

	"charm.land/lipgloss/v2"

	"github.com/gammons/slk/internal/ui/cardlist"
	"github.com/gammons/slk/internal/ui/draftlist"
	"github.com/gammons/slk/internal/ui/styles"
)

// Model is the drafts list.
type Model struct {
	rows     []draftlist.Row
	selected int
	focused  bool
	list     cardlist.Model
	gen      int
	version  int64
}

// New returns an empty list.
func New() Model { return Model{} }

// Version increments when View could change.
func (m *Model) Version() int64 { return m.version }

func (m *Model) dirty() { m.version++ }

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
	m.gen++
	m.list.Resnap()
	m.bind()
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
	m.bind()
	m.list.ScrollUp(n, m.selected)
	m.dirty()
}

// ScrollDown moves the viewport down without moving the selection.
func (m *Model) ScrollDown(n int) {
	if n <= 0 {
		return
	}
	m.bind()
	m.list.ScrollDown(n, m.selected)
	m.dirty()
}

// ClickAt selects the card whose visual line contains rowY. False when
// the click misses a card.
func (m *Model) ClickAt(rowY int) bool {
	if rowY < 0 || len(m.rows) == 0 {
		return false
	}
	m.bind()
	idx, hit := m.list.ClickAt(rowY)
	if !hit {
		return false
	}
	if m.selected != idx {
		m.selected = idx
		m.dirty()
	}
	return true
}

// View renders height lines of width columns. An empty list is the
// centred "no drafts" line.
func (m *Model) View(height, width int) string {
	if width < 1 {
		width = 1
	}
	if height < 1 {
		height = 1
	}
	if len(m.rows) == 0 {
		return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center,
			lipgloss.NewStyle().Foreground(styles.TextMuted).Render("no drafts"))
	}
	m.bind()
	return m.list.View(height, width, m.selected, m.focused)
}

func (m *Model) bind() {
	m.list.SetSource(len(m.rows), false, m.item, m.headerLine, nil)
	m.list.Note(m.gen, 0)
}

func (m *Model) item(i int) cardlist.Item {
	r := m.rows[i]
	// The draft id stays put across edits, so a new preview replaces the
	// cached wrap instead of adding another entry. Rows built without an
	// id (tests) key on the destination alone.
	key := r.ID
	if key == "" {
		key = r.Destination
	}
	return cardlist.Item{Key: key, Body: r.Preview}
}

func (m *Model) headerLine(i, _ int, selected bool) string {
	r := m.rows[i]
	dest := lipgloss.NewStyle().Foreground(styles.Primary).Bold(true)
	if selected {
		dest = dest.Foreground(styles.Accent)
	}
	muted := lipgloss.NewStyle().Foreground(styles.TextMuted)
	header := dest.Render(r.Destination) + "  " + muted.Render("· "+r.Age)
	if r.Marker != "" {
		header += "  " + muted.Render("["+r.Marker+"]")
	}
	return header
}
