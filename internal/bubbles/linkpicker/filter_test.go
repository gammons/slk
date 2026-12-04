package linkpicker

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func filterItems() []Item {
	return []Item{
		{URL: "https://docs.example/design", Label: "Design doc"},
		{URL: "https://b.example/roadmap"},
		{URL: "https://menu.example/today", Label: "Café Menu"},
		{URL: "https://docs.example/notes", Label: "Meeting notes"},
	}
}

// press feeds keys to m, failing if any of them picks a row.
func press(t *testing.T, m *Model, keys ...string) {
	t.Helper()
	for _, k := range keys {
		if it, ok := m.HandleKey(k); ok {
			t.Fatalf("key %q picked %+v", k, it)
		}
	}
}

// shown returns the indices (into Open's slice) of the rows the filter shows.
func shown(m *Model) []int {
	out := make([]int, 0, len(m.filtered))
	for _, i := range m.filtered {
		out = append(out, m.items[i].Index)
	}
	return out
}

func equalInts(a, b []int) bool {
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

func TestFilterMatchesLabelIgnoringCaseAndAccents(t *testing.T) {
	m := New(WithWidth(100))
	m.Open("Open link", filterItems())
	press(t, m, "/", "C", "A", "F", "E")
	if got := shown(m); !equalInts(got, []int{2}) {
		t.Fatalf("filter %q shows %v, want [2]", m.Query(), got)
	}
	press(t, m, "backspace", "backspace", "backspace", "backspace", "d", "e", "s", "i", "g", "n", "space", "d")
	if got := shown(m); !equalInts(got, []int{0}) {
		t.Fatalf("filter %q shows %v, want [0]", m.Query(), got)
	}
}

func TestFilterMatchesURL(t *testing.T) {
	m := New(WithWidth(100))
	m.Open("Open link", filterItems())
	press(t, m, "/")
	for _, r := range "b.example" {
		press(t, m, string(r))
	}
	if got := shown(m); !equalInts(got, []int{1}) {
		t.Fatalf("filter %q shows %v, want [1] (a row with no label)", m.Query(), got)
	}
}

func TestEscClearsFilterThenCloses(t *testing.T) {
	m := New(WithWidth(100))
	m.Open("Open link", filterItems())
	press(t, m, "/", "q") // q is text while filtering, not close
	if !m.IsVisible() || m.Query() != "q" {
		t.Fatalf("after / q: visible=%v query=%q, want open with query \"q\"", m.IsVisible(), m.Query())
	}
	press(t, m, "esc")
	if !m.IsVisible() {
		t.Fatal("first esc closed the picker; want it to clear the filter")
	}
	if m.IsFiltering() || m.Query() != "" || len(shown(m)) != 4 {
		t.Fatalf("after first esc: filtering=%v query=%q rows=%v, want all rows, no filter",
			m.IsFiltering(), m.Query(), shown(m))
	}
	press(t, m, "esc")
	if m.IsVisible() {
		t.Fatal("second esc did not close the picker")
	}

	m.Open("Open link", filterItems())
	press(t, m, "q")
	if m.IsVisible() {
		t.Fatal("q with no filter did not close the picker")
	}
}

func TestEnterPicksHighlightedFilteredRow(t *testing.T) {
	m := New(WithWidth(100))
	m.Open("Open link", filterItems())
	press(t, m, "/", "d", "o", "c", "s", "down") // rows 0 and 3 (docs.example)
	it, ok := m.HandleKey("enter")
	if !ok {
		t.Fatal("enter on a filtered row picked nothing")
	}
	if it.Index != 3 || it.URL != "https://docs.example/notes" {
		t.Fatalf("enter picked %+v, want item 3", it)
	}
	if m.IsVisible() {
		t.Error("picker still open after enter")
	}
}

func TestSelectionStaysOnFilteredRows(t *testing.T) {
	m := New(WithWidth(100))
	m.Open("Open link", filterItems())
	press(t, m, "j", "j", "j") // last row
	press(t, m, "/", "c", "a", "f", "e")
	if m.Selected() != 0 || len(m.filtered) != 1 {
		t.Fatalf("after narrowing to one row: selected=%d rows=%v, want 0 of 1", m.Selected(), shown(m))
	}
	press(t, m, "down", "down")
	if m.Selected() != 0 {
		t.Fatalf("down past the last filtered row: selected=%d, want 0", m.Selected())
	}

	press(t, m, "z", "z")
	if len(m.filtered) != 0 || m.Selected() != 0 {
		t.Fatalf("no matches: selected=%d rows=%v, want 0 of 0", m.Selected(), shown(m))
	}
	press(t, m, "down", "up")
	if _, ok := m.HandleKey("enter"); ok || !m.IsVisible() {
		t.Fatal("enter with no matching rows picked something or closed the picker")
	}

	press(t, m, "backspace", "backspace", "backspace", "backspace", "backspace", "backspace")
	if len(m.filtered) != 4 || m.Selected() != 0 {
		t.Fatalf("filter emptied: selected=%d rows=%v, want 0 of 4", m.Selected(), shown(m))
	}
	press(t, m, "down", "down", "down")
	if it, ok := m.HandleKey("enter"); !ok || it.Index != 3 {
		t.Fatalf("enter after the list grew back picked %+v (%v), want item 3", it, ok)
	}
}

func TestViewShowsFilter(t *testing.T) {
	m := New(WithWidth(100))
	m.Open("Open link", filterItems())
	if v := ansi.Strip(m.View()); !strings.Contains(v, "/ filter") {
		t.Errorf("footer does not mention / filter:\n%s", v)
	}
	press(t, m, "/", "m", "e", "n", "u")
	v := ansi.Strip(m.View())
	if !strings.Contains(v, "menu█") {
		t.Errorf("filter line missing:\n%s", v)
	}
	if strings.Contains(v, "Design doc") || !strings.Contains(v, "Café Menu") {
		t.Errorf("view does not show only the matching row:\n%s", v)
	}
	press(t, m, "x")
	if v := ansi.Strip(m.View()); !strings.Contains(v, "No matches") {
		t.Errorf("no-match view missing its notice:\n%s", v)
	}
}
