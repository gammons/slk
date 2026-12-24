package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/emoji"
)

func openEmojiPopup(t *testing.T) (*App, int) {
	t.Helper()
	a := newTestAppWithMessages(t)
	a.SetMode(ModeInsert)
	a.compose.SetEmojiEntries([]emoji.EmojiEntry{
		{Name: "rock", Display: "🪨"},
		{Name: "rocket", Display: "🚀"},
		{Name: "rose", Display: "🌹"},
	})
	_ = a.compose.Focus()
	for _, r := range ":ro" {
		a.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if !a.compose.IsEmojiActive() {
		t.Fatal("precondition: emoji popup did not open")
	}
	_ = a.View()
	top, rows := a.layout.MsgPopup()
	if rows == 0 {
		t.Fatal("precondition: popup geometry was not recorded")
	}
	return a, top
}

func TestEmojiPopupClickInsertsRow(t *testing.T) {
	a, top := openEmojiPopup(t)
	a.Update(tea.MouseClickMsg{
		X: a.layout.SidebarEnd() + 2, Y: top + 2, Button: tea.MouseLeft,
	})
	if got := a.compose.Value(); !strings.Contains(got, ":rock: ") {
		t.Errorf("value = %q, want the clicked :rock:", got)
	}
	if a.compose.IsEmojiActive() {
		t.Error("popup stayed open after the click")
	}
}

func TestEmojiPopupWheelMovesHighlight(t *testing.T) {
	a, top := openEmojiPopup(t)
	a.Update(tea.MouseWheelMsg{
		X: a.layout.SidebarEnd() + 2, Y: top + 2, Button: tea.MouseWheelDown,
	})
	a.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := a.compose.Value(); !strings.Contains(got, ":rocket: ") {
		t.Errorf("value = %q, want the second match :rocket:", got)
	}
}

func TestNarrowMoonEmojiPopupClickHitsTheRenderedFace(t *testing.T) {
	a := newTestAppWithMessages(t)
	a.width, a.sidebarVisible = 34, false
	a.SetMode(ModeInsert)
	a.compose.SetEmojiEntries(emoji.BuildEntries(nil))
	_ = a.compose.Focus()
	for _, r := range ":moon_with_face" {
		a.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	view := stripANSI(a.View().Content)
	if !a.compose.IsEmojiActive() || a.computeFrame().MsgWidth-2 > 32 {
		t.Fatal("expected emoji autocomplete in a narrow composer")
	}
	for y, line := range strings.Split(view, "\n") {
		if !strings.Contains(line, "🌝") {
			continue
		}
		a.Update(tea.MouseClickMsg{X: a.layout.SidebarEnd() + 2, Y: y, Button: tea.MouseLeft})
		if got, want := a.compose.Value(), ":full_moon_with_face: "; got != want {
			t.Errorf("clicking the visible full moon face inserted %q, want %q", got, want)
		}
		return
	}
	t.Fatal("could not find the full moon face glyph in the popup")
}
