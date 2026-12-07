package searchresults

import (
	"slices"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
)

func completionModel() Model {
	m := New()
	m.Open()
	m.SetCompletions(
		[]string{"ops", "general", "gamedev"},
		[]Person{{"zed", "Ali Zed"}, {"alice", "Alice Smith"}, {"bob", "Bob Alison"}, {"carol", "Carol"}},
	)
	return m
}

func typeQuery(m *Model, q string) {
	for _, r := range q {
		m.HandleKey(string(r))
	}
}

func suggestionValues(m Model) []string {
	var out []string
	for _, sg := range m.sugg {
		out = append(out, sg.value)
	}
	return out
}

func TestCompletionSuggestsModifierValues(t *testing.T) {
	for _, tc := range []struct {
		query string
		want  []string
	}{
		{"deploy in:g", []string{"#gamedev", "#general"}},
		{"in:#gen", []string{"#general"}},
		{"IN:ops", []string{"#ops"}},
		{"in:", []string{"#gamedev", "#general", "#ops"}},
		// Handle prefixes first, then display-name words, each sorted.
		{"from:ali", []string{"@alice", "@bob", "@zed"}},
		{"to:@car", []string{"@carol"}},
		{"with:smi", []string{"@alice"}},
		{"in:nope", nil},
		{"before:2026", nil},
		{"in:general ", nil}, // a finished token: nothing under the cursor
		{"general", nil},
	} {
		m := completionModel()
		typeQuery(&m, tc.query)
		if got := suggestionValues(m); !slices.Equal(got, tc.want) {
			t.Errorf("%q: suggestions = %q, want %q", tc.query, got, tc.want)
		}
	}
}

func TestCompletionCapsSuggestions(t *testing.T) {
	m := New()
	m.Open()
	m.SetCompletions([]string{"a1", "a2", "a3", "a4", "a5", "a6", "a7"}, nil)
	typeQuery(&m, "in:a")
	if len(m.sugg) != maxSuggestions {
		t.Fatalf("got %d suggestions, want %d", len(m.sugg), maxSuggestions)
	}
}

func TestCompletionTabAcceptsFirstOrHighlighted(t *testing.T) {
	m := completionModel()
	typeQuery(&m, "deploy in:g")
	m.HandleKey("tab")
	if m.Query() != "deploy in:#gamedev " || len(m.sugg) != 0 {
		t.Fatalf("after tab: query %q, %d suggestions", m.Query(), len(m.sugg))
	}

	m = completionModel()
	typeQuery(&m, "from:ali")
	m.HandleKey("down")
	m.HandleKey("down")
	m.HandleKey("tab")
	if m.Query() != "from:@bob " {
		t.Fatalf("after down, down, tab: query %q", m.Query())
	}
}

// Enter submits the typed text unless a suggestion was highlighted with
// up/down; up past the first row clears the highlight again.
func TestCompletionEnter(t *testing.T) {
	m := completionModel()
	typeQuery(&m, "in:g")
	if act := m.HandleKey("enter"); act != ActionSubmit || m.Query() != "in:g" {
		t.Fatalf("enter with nothing highlighted: action %v, query %q", act, m.Query())
	}
	if m.HandleKey("tab"); m.Query() != "in:g" {
		t.Fatalf("tab while loading changed the query to %q", m.Query())
	}

	m = completionModel()
	typeQuery(&m, "in:g")
	m.HandleKey("down")
	if act := m.HandleKey("enter"); act != ActionNone || m.Query() != "in:#gamedev " {
		t.Fatalf("enter on a highlighted row: action %v, query %q", act, m.Query())
	}

	m = completionModel()
	typeQuery(&m, "in:g")
	m.HandleKey("down")
	m.HandleKey("up")
	if act := m.HandleKey("enter"); act != ActionSubmit {
		t.Fatalf("enter after down, up: action %v, want submit", act)
	}
}

func TestCompletionEscHidesThenCloses(t *testing.T) {
	m := completionModel()
	typeQuery(&m, "in:g")
	if act := m.HandleKey("esc"); act != ActionNone || !m.IsVisible() || len(m.sugg) != 0 {
		t.Fatalf("first esc: action %v, visible %v, %d suggestions", act, m.IsVisible(), len(m.sugg))
	}
	m.HandleKey("e")
	if len(m.sugg) == 0 {
		t.Fatal("typing after esc did not bring the suggestions back")
	}
	m.HandleKey("esc")
	if act := m.HandleKey("esc"); act != ActionClose || m.IsVisible() {
		t.Fatalf("second esc: action %v, visible %v", act, m.IsVisible())
	}
}

// The rows render under the input and BoxSize still matches the render,
// including on a terminal too short for every row.
func TestCompletionRowsRenderInsideBox(t *testing.T) {
	for _, h := range []int{40, 12} {
		m := completionModel()
		typeQuery(&m, "from:ali")
		m.HandleKey("down")
		view := m.View(100, h)
		if !strings.Contains(view, "@alice") || !strings.Contains(view, "Alice Smith") {
			t.Errorf("h=%d: view lacks the first suggestion:\n%s", h, view)
		}
		if _, bh := m.BoxSize(100, h); lipgloss.Height(view) != bh {
			t.Errorf("h=%d: rendered height %d, BoxSize %d", h, lipgloss.Height(view), bh)
		}
	}
}
