// Package linkpicker provides the modal overlay that lets the user
// pick one item from a message: which link to open (the `o`
// keybinding) or which file attachment to download (the `d`
// keybinding). The chosen item is dispatched as ui.OpenLinkMsg or
// ui.DownloadFileMsg by the mode handler, depending on the kind the
// App recorded when opening the picker.
//
// The model owns its width and styles: the App maps the theme onto Styles
// (linkPickerStyles), pushes it with SetStyles, pushes the terminal width
// with SetWidth, and composites View's box over a dimmed background.
package linkpicker

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/gammons/slk/internal/bubbles/chrome"
	"github.com/gammons/slk/internal/text"
)

// Item is one selectable row.
type Item struct {
	URL   string
	Label string // filename for file rows; link label (may be empty) for links
	// Detail is trailing muted info shown after the label (e.g. file
	// size). Empty for link rows.
	Detail string
	// InApp marks links that the router will navigate inside slk
	// (active-workspace archive permalinks); rendered with a badge.
	InApp bool
	// Index is the item's position in the slice passed to Open,
	// assigned by Open so the dispatcher can map the chosen row back
	// to its source data.
	Index int
}

// Styles is everything the picker draws with. The App maps the theme onto
// it and pushes it on open and on every theme change.
type Styles struct {
	// Chrome is the shared dialog styling (box, rows, footer).
	Chrome chrome.Styles
	// Badge styles the trailing " [slk]" mark on in-app links.
	Badge lipgloss.Style
}

// Option configures a Model at construction.
type Option func(*Model)

// WithStyles sets the initial styles.
func WithStyles(s Styles) Option { return func(m *Model) { m.styles = s } }

// WithWidth sets the terminal width the box is sized from.
func WithWidth(w int) Option { return func(m *Model) { m.width = w } }

// Model is the picker overlay state.
type Model struct {
	title     string
	items     []Item
	filtered  []int // indices into items matching query, in order
	selected  int   // index into filtered
	query     string
	filtering bool // true while typing in the / filter line
	visible   bool
	styles    Styles
	width     int
}

var _ chrome.Dialog = (*Model)(nil)

// New creates a hidden picker.
func New(opts ...Option) *Model {
	m := &Model{}
	for _, o := range opts {
		o(m)
	}
	return m
}

// SetStyles replaces the picker's styles.
func (m *Model) SetStyles(s Styles) { m.styles = s }

// SetWidth sets the terminal width the box is sized from: 60% of it,
// between 40 and 80 columns, and at most width-2.
func (m *Model) SetWidth(w int) { m.width = w }

// Open shows the picker over items with the given dialog title, first
// row selected.
func (m *Model) Open(title string, items []Item) {
	m.title = title
	m.items = items
	for i := range m.items {
		m.items[i].Index = i
	}
	m.selected = 0
	m.query = ""
	m.filtering = false
	m.filter()
	m.visible = true
}

// Close hides the picker and drops its items.
func (m *Model) Close() {
	m.visible = false
	m.items = nil
	m.filtered = nil
	m.selected = 0
	m.query = ""
	m.filtering = false
}

// IsVisible reports whether the picker is showing.
func (m *Model) IsVisible() bool { return m.visible }

// Title returns the dialog title set by Open.
func (m *Model) Title() string { return m.title }

// Items returns every row passed to Open, filtered or not.
func (m *Model) Items() []Item { return m.items }

// Selected returns the highlighted row's index among the rows the
// filter shows.
func (m *Model) Selected() int { return m.selected }

// Query returns the filter text.
func (m *Model) Query() string { return m.query }

// IsFiltering reports whether the user is typing in the filter line.
func (m *Model) IsFiltering() bool { return m.filtering }

// HandleKey processes one key. Returns (item, true) when the user
// chose a row with enter (the picker closes itself); (Item{}, false)
// otherwise.
//
// The picker opens navigating: j/k and the arrows move, / starts the
// filter, esc/q close without choosing. While filtering, printable
// runes and backspace edit the query (matched against each row's label
// and URL, case- and accent-insensitively), the arrows still move, and
// esc clears the filter and goes back to navigating. Enter picks the
// highlighted row either way.
func (m *Model) HandleKey(key string) (Item, bool) {
	switch key {
	case "enter":
		if len(m.filtered) == 0 {
			return Item{}, false
		}
		item := m.items[m.filtered[m.selected]]
		m.Close()
		return item, true
	case "esc":
		if m.filtering {
			m.filtering = false
			m.setQuery("")
			return Item{}, false
		}
		m.Close()
		return Item{}, false
	case "down":
		m.move(1)
		return Item{}, false
	case "up":
		m.move(-1)
		return Item{}, false
	}

	if !m.filtering {
		switch key {
		case "q":
			m.Close()
		case "j":
			m.move(1)
		case "k":
			m.move(-1)
		case "/":
			m.filtering = true
		}
		return Item{}, false
	}

	switch key {
	case "backspace":
		if m.query != "" {
			_, n := utf8.DecodeLastRuneInString(m.query)
			m.setQuery(m.query[:len(m.query)-n])
		}
	case "space":
		// bubbletea v2's Key.String() renders a literal space as "space".
		m.setQuery(m.query + " ")
	default:
		if r := []rune(key); len(r) == 1 && unicode.IsPrint(r[0]) {
			m.setQuery(m.query + key)
		}
	}
	return Item{}, false
}

// Paste appends pasted text to the filter, flattening newlines to
// spaces since the filter is one line. It does nothing unless the user
// is typing in the filter line.
func (m *Model) Paste(text string) {
	if !m.filtering {
		return
	}
	text = strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ").Replace(text)
	m.setQuery(m.query + text)
}

// move shifts the highlight by delta, staying on the filtered rows.
func (m *Model) move(delta int) {
	if next := m.selected + delta; next >= 0 && next < len(m.filtered) {
		m.selected = next
	}
}

// setQuery replaces the filter text, re-filters and highlights the
// first match.
func (m *Model) setQuery(q string) {
	m.query = q
	m.selected = 0
	m.filter()
}

// filter rebuilds filtered from query, keeping Open's order, and clamps
// the selection to the rows left.
func (m *Model) filter() {
	m.filtered = m.filtered[:0]
	q := text.Fold(m.query)
	for i, it := range m.items {
		if q == "" ||
			strings.Contains(text.Fold(it.Label), q) ||
			strings.Contains(text.Fold(it.URL), q) {
			m.filtered = append(m.filtered, i)
		}
	}
	if m.selected >= len(m.filtered) {
		m.selected = max(len(m.filtered)-1, 0)
	}
}
