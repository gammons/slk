package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/gammons/slk/internal/ui/sidebar"
)

// filterApp is an App on C1 with the sidebar focused over three
// channels, one with an accented name.
func filterApp(t *testing.T) *App {
	t.Helper()
	a := newTestApp(t, withSize(120, 30),
		withChannels(
			sidebar.ChannelItem{ID: "C1", Name: "general", Type: "channel"},
			sidebar.ChannelItem{ID: "C2", Name: "random", Type: "channel"},
			sidebar.ChannelItem{ID: "C3", Name: "Café-jokes", Type: "channel"},
		),
		withMessages(normalMessages()...),
		withActiveChannel("C1"),
		withRender(),
	)
	a.focusedPanel = PanelSidebar
	return a
}

func typeFilter(a *App, s string) {
	for _, r := range s {
		a.Update(keyPress(r))
	}
}

func visibleIDs(a *App) []string {
	var ids []string
	for _, it := range a.sidebar.VisibleItems() {
		ids = append(ids, it.ID)
	}
	return ids
}

func TestSlashWithSidebarFocusOpensFilter(t *testing.T) {
	a := filterApp(t)
	a.Update(keyPress('/'))
	if a.mode != ModeSidebarFilter {
		t.Fatalf("mode = %v, want ModeSidebarFilter", a.mode)
	}
	if got := a.statusbar.Search(); got != "" {
		t.Errorf("statusbar search = %q, want empty (no message search)", got)
	}
	if !strings.Contains(a.View().Content, "Filter channels") {
		t.Error("filter line not drawn in the sidebar")
	}
}

func TestSlashWithMessagesFocusStillSearchesMessages(t *testing.T) {
	a := filterApp(t)
	focusMessages(t, a)
	a.Update(keyPress('/'))
	if a.mode != ModeSearch {
		t.Fatalf("mode = %v, want ModeSearch", a.mode)
	}
	if got := a.statusbar.Search(); got != "/" {
		t.Errorf("statusbar search = %q, want %q", got, "/")
	}
}

func TestSidebarFilterTypingNarrows(t *testing.T) {
	a := filterApp(t)
	a.Update(keyPress('/'))
	// j and k type rather than move; "cafe" matches "Café" (fold).
	typeFilter(a, "CAFE")
	if got := visibleIDs(a); len(got) != 1 || got[0] != "C3" {
		t.Fatalf("visible = %v, want [C3]", got)
	}
	if id := a.sidebar.SelectedID(); id != "C3" {
		t.Errorf("cursor on %q, want the first match C3", id)
	}
	a.Update(keyCode(tea.KeyBackspace))
	a.Update(keyCode(tea.KeyBackspace))
	a.Update(keyCode(tea.KeyBackspace))
	a.Update(keyCode(tea.KeyBackspace))
	typeFilter(a, "jk")
	if a.sidebar.Filter() != "jk" {
		t.Errorf("filter = %q, want %q (j/k must type)", a.sidebar.Filter(), "jk")
	}
	if got := visibleIDs(a); len(got) != 0 {
		t.Errorf("visible = %v, want none", got)
	}
	if !strings.Contains(a.View().Content, "jk█") {
		t.Error("typed filter text not drawn")
	}
}

func TestSidebarFilterArrowsMoveWithinMatches(t *testing.T) {
	a := filterApp(t)
	a.Update(keyPress('/'))
	typeFilter(a, "r") // general, random
	if id := a.sidebar.SelectedID(); id != "C1" {
		t.Fatalf("cursor on %q, want C1", id)
	}
	a.Update(keyMod('n', tea.ModCtrl))
	if id := a.sidebar.SelectedID(); id != "C2" {
		t.Errorf("after ctrl+n cursor on %q, want C2", id)
	}
	a.Update(keyCode(tea.KeyUp))
	if id := a.sidebar.SelectedID(); id != "C1" {
		t.Errorf("after up cursor on %q, want C1", id)
	}
	if a.mode != ModeSidebarFilter {
		t.Errorf("mode = %v, want ModeSidebarFilter", a.mode)
	}
}

func TestSidebarFilterEnterOpensAndClears(t *testing.T) {
	a := filterApp(t)
	a.Update(keyPress('/'))
	typeFilter(a, "rand")
	msgs := pressKey(t, a, keyCode(tea.KeyEnter))
	var sel *ChannelSelectedMsg
	for _, m := range msgs {
		if s, ok := m.(ChannelSelectedMsg); ok {
			sel = &s
		}
	}
	if sel == nil || sel.ID != "C2" {
		t.Fatalf("Enter selected %+v, want C2", sel)
	}
	if a.mode != ModeNormal {
		t.Errorf("mode = %v, want ModeNormal", a.mode)
	}
	if a.sidebar.Filter() != "" || len(visibleIDs(a)) != 3 {
		t.Errorf("filter = %q visible = %v, want the full list", a.sidebar.Filter(), visibleIDs(a))
	}
	if a.activeChannelID != "C2" {
		t.Errorf("active channel = %q, want C2", a.activeChannelID)
	}
}

func TestSidebarFilterEscClearsAndKeepsFocus(t *testing.T) {
	a := filterApp(t)
	a.Update(keyPress('/'))
	typeFilter(a, "rand")
	a.Update(keyCode(tea.KeyEscape))
	if a.mode != ModeNormal {
		t.Errorf("mode = %v, want ModeNormal", a.mode)
	}
	if a.focusedPanel != PanelSidebar {
		t.Errorf("focus = %v, want the sidebar", a.focusedPanel)
	}
	if a.sidebar.Filter() != "" || len(visibleIDs(a)) != 3 {
		t.Errorf("filter = %q visible = %v, want the full list", a.sidebar.Filter(), visibleIDs(a))
	}
	if a.activeChannelID != "C1" {
		t.Errorf("active channel = %q, want C1 (Esc opens nothing)", a.activeChannelID)
	}
	if strings.Contains(a.View().Content, "Filter channels") {
		t.Error("filter line still drawn after Esc")
	}
}

func TestSidebarFilterPasteNarrows(t *testing.T) {
	a := filterApp(t)
	a.Update(keyPress('/'))
	a.Update(tea.PasteMsg{Content: "ran\ndom"})
	if got := a.sidebar.Filter(); got != "ran dom" {
		t.Fatalf("filter = %q, want the pasted text with the newline as a space", got)
	}
	a.sidebar.SetFilter("")
	a.Update(tea.PasteMsg{Content: "rand"})
	if got := visibleIDs(a); len(got) != 1 || got[0] != "C2" {
		t.Errorf("visible = %v, want [C2] after pasting \"rand\"", got)
	}
}

// The filter line keeps the end of a long query and never leaves a
// combining mark behind alone at the cut.
func TestSidebarFilterLineKeepsCombiningMarks(t *testing.T) {
	q := strings.Repeat("é", 20) // 20 cells, each an e plus an acute
	out := ansi.Strip(sidebarFilterLine(q, 10))
	if !strings.Contains(out, "é") {
		t.Fatalf("filter line lost the combining marks: %q", out)
	}
	if strings.Contains(out, "…́") || strings.Contains(out, " ́") {
		t.Errorf("a combining mark was cut loose: %q", out)
	}
}
