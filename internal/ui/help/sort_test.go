package help

import (
	"github.com/charmbracelet/x/ansi"
	"strings"
	"testing"
)

func keys(es []Entry) string {
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = e.Key
	}
	return strings.Join(out, " ")
}

// sortEntries arrive in FromKeyMap's description order.
func sortEntries() []Entry {
	return []Entry{
		{Key: "a", Desc: "add reaction"},
		{Key: "G", Desc: "bottom"},
		{Key: "ctrl+a", Desc: "channel picker"},
		{Key: "g", Desc: "top"},
		{Key: "/", Desc: "search"},
		{Key: "a", Desc: "zzz also on a"},
	}
}

func TestSortToggleOrdersByKey(t *testing.T) {
	m := New()
	m.SetEntries(sortEntries())
	m.Open()
	if m.SortedByKey() {
		t.Fatal("default sort should be by description")
	}
	m.HandleKey("s")
	if !m.SortedByKey() {
		t.Fatal("s should sort by key")
	}
	// Case-folded key order; g before G; the two bindings on "a" keep
	// description order.
	want := "/ a a ctrl+a g G"
	if got := keys(m.VisibleEntries()); got != want {
		t.Errorf("by key = %q, want %q", got, want)
	}
	if es := m.VisibleEntries(); es[1].Desc != "add reaction" || es[2].Desc != "zzz also on a" {
		t.Errorf("ties should stay in description order, got %q then %q", es[1].Desc, es[2].Desc)
	}
	m.HandleKey("s")
	if got, want := keys(m.VisibleEntries()), "a G ctrl+a g / a"; got != want {
		t.Errorf("second s should restore description order: got %q, want %q", got, want)
	}
}

func TestSortToggleKeepsSelection(t *testing.T) {
	m := New()
	m.SetEntries(sortEntries())
	m.Open()
	m.HandleKey("j")
	m.HandleKey("j") // ctrl+a / channel picker
	m.HandleKey("s")
	if got := m.VisibleEntries()[m.Selected()].Desc; got != "channel picker" {
		t.Errorf("selection after toggle = %q, want channel picker", got)
	}
}

// The reporter's case (#431): searching "a" by description lists every
// binding whose description has an "a". Sorted by key, it matches keys only.
func TestSortByKeyFiltersKeyColumnOnly(t *testing.T) {
	m := New()
	m.SetEntries(sortEntries())
	m.Open()
	m.HandleKey("/")
	m.HandleKey("a")
	if n := len(m.VisibleEntries()); n != 4 {
		t.Fatalf("by description, 'a' should match 4 (search via its desc), got %d", n)
	}
	m.HandleKey("enter")
	m.HandleKey("s")
	if got, want := keys(m.VisibleEntries()), "a a ctrl+a"; got != want {
		t.Errorf("by key, 'a' = %q, want %q", got, want)
	}
}

func TestSInSearchIsTyped(t *testing.T) {
	m := New()
	m.SetEntries(sortEntries())
	m.Open()
	m.HandleKey("/")
	m.HandleKey("s")
	if m.SortedByKey() {
		t.Error("s while searching should type, not toggle sort")
	}
	if m.Query() != "s" {
		t.Errorf("query = %q, want s", m.Query())
	}
}

func TestSortByKeySurvivesReopen(t *testing.T) {
	m := New()
	m.SetEntries(sortEntries())
	m.Open()
	m.HandleKey("s")
	m.Close()
	m.Open()
	if !m.SortedByKey() {
		t.Error("sort mode should persist across Open")
	}
}

func TestFooterShowsSortHint(t *testing.T) {
	m := New()
	m.SetEntries(sortEntries())
	m.Open()
	if v := m.ViewOverlay(100, 40, ""); !strings.Contains(v, "s by key") {
		t.Error("footer should offer s by key")
	}
	m.HandleKey("s")
	if v := m.ViewOverlay(100, 40, ""); !strings.Contains(v, "s by name") {
		t.Error("footer should offer s by name when sorted by key")
	}
}

// TestByKeyHintFitsNarrowBox: the by-key hint must not wrap at the
// narrowest box, or the rows move down while ClickRow keeps the fixed
// listTopOffset and clicks land one binding low.
func TestByKeyHintFitsNarrowBox(t *testing.T) {
	m := New()
	m.SetEntries(sortEntries())
	m.Open()
	m.HandleKey("s")
	if !m.ClickRow(40, 24, listTopOffset()+2) {
		t.Fatal("ClickRow on a populated row should return true")
	}
	lines := strings.Split(ansi.Strip(m.renderBox(40, 24)), "\n")
	row := listTopOffset() + 2
	if row >= len(lines) || !strings.Contains(lines[row], "▌") {
		t.Errorf("clicked box row %d is not the highlighted one:\n%s", row, strings.Join(lines, "\n"))
	}
}
