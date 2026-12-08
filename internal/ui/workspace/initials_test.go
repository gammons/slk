package workspace

import (
	"strings"
	"testing"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// TestWorkspaceInitials: the initials are characters, not bytes, so a name
// that starts with a multibyte character keeps whole characters and never
// yields U+FFFD (#594).
func TestWorkspaceInitials(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", "?"},
		{"blank", "   ", "?"},
		{"one word", "Acme", "AC"},
		{"one short word", "A", "A"},
		{"two words", "Acme Corp", "AC"},
		{"two words, lower case", "acme corp", "AC"},
		{"extra spaces", "  acme   corp  ", "AC"},
		{"one Japanese word", "日本語ワークスペース", "日本"},
		{"one Japanese character", "語", "語"},
		{"two Japanese words", "日本語 ワークスペース", "日ワ"},
		{"Japanese then ASCII", "日本 team", "日T"},
		{"ASCII then Japanese", "team 日本", "T日"},
		{"Korean", "슬랙 워크스페이스", "슬워"},
		{"Cyrillic", "Тест Проект", "ТП"},
		{"accented", "Über Änderung", "ÜÄ"},
		{"emoji", "🎉 party", "🎉P"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := WorkspaceInitials(c.in)
			if got != c.want {
				t.Fatalf("WorkspaceInitials(%q) = %q, want %q", c.in, got, c.want)
			}
			if !utf8.ValidString(got) {
				t.Fatalf("WorkspaceInitials(%q) = %q is not valid UTF-8", c.in, got)
			}
		})
	}
}

// TestWorkspaceInitialsKeepsWholeCharacters: a two-byte or three-byte first
// character used to be cut in half by the byte slice, which the rail and the
// window title then showed as "". Check the exact bytes, since a broken
// string can still be the length the old code wanted.
func TestWorkspaceInitialsKeepsWholeCharacters(t *testing.T) {
	for _, in := range []string{"日本語", "日本語 ワークスペース", "한국어", "Ωμέγα"} {
		got := WorkspaceInitials(in)
		if utf8.RuneCountInString(got) > 2 {
			t.Errorf("WorkspaceInitials(%q) = %q: %d characters, want at most 2", in, got, utf8.RuneCountInString(got))
		}
		for _, r := range got {
			if r == utf8.RuneError {
				t.Fatalf("WorkspaceInitials(%q) = %q contains U+FFFD", in, got)
			}
		}
	}
}

// TestWorkspaceRailWideInitialsStayOneRow: initials made of wide (two-column)
// characters take four of the rail's six columns. Each workspace must still
// occupy one row — otherwise lipgloss wraps it, the rows below move down, and
// a click selects the wrong workspace — so the rail keeps every line at its
// width and ClickAt still finds the drawn rows.
func TestWorkspaceRailWideInitialsStayOneRow(t *testing.T) {
	names := []string{"日本語ワークスペース", "Acme Corp", "한국 워크스페이스"}
	items := make([]WorkspaceItem, 0, len(names))
	for i, name := range names {
		items = append(items, WorkspaceItem{ID: string(rune('A' + i)), Name: name, Initials: WorkspaceInitials(name)})
	}
	m := New(items, 0)

	lines := strings.Split(ansi.Strip(m.View(10)), "\n")
	for _, line := range lines {
		if w := lipgloss.Width(line); w != m.Width() {
			t.Fatalf("rail line %q is %d columns wide, want %d", line, w, m.Width())
		}
	}

	for i, item := range items {
		got, ok := m.ClickAt(1 + 2*i)
		if !ok {
			t.Fatalf("ClickAt(%d): no workspace, want %s", 1+2*i, item.ID)
		}
		if got.ID != item.ID {
			t.Fatalf("ClickAt(%d) = %s, want %s", 1+2*i, got.ID, item.ID)
		}
	}
	if _, ok := m.ClickAt(1 + 2*len(items)); ok {
		t.Fatalf("ClickAt(%d) found a workspace past the last item", 1+2*len(items))
	}
}
