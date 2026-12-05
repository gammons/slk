package ui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
)

// vimApp is an App with compose.vim_mode on, in insert mode on the
// channel composer.
func vimApp(t *testing.T) *App {
	t.Helper()
	a := newTestApp(t, insertOpts()...)
	a.SetComposeVimMode(true)
	a.handleKey(keyPress('i'))
	if a.mode != ModeInsert {
		t.Fatalf("precondition: mode = %v, want INSERT", a.mode)
	}
	return a
}

// typeKeys feeds keys through handleKey; "<esc>" and "<cr>" are special.
func vimTypeKeys(a *App, keys ...string) tea.Cmd {
	var cmd tea.Cmd
	for _, k := range keys {
		switch k {
		case "<esc>":
			cmd = a.handleKey(keyCode(tea.KeyEscape))
		case "<cr>":
			cmd = a.handleKey(keyCode(tea.KeyEnter))
		default:
			for _, r := range k {
				cmd = a.handleKey(keyPress(r))
			}
		}
	}
	return cmd
}

func TestComposeNormal_EscKeepsComposerAndEditsWithVi(t *testing.T) {
	a := vimApp(t)
	a.compose.SetValue("one\ntwo\nthree")
	a.compose.MoveCursorToEnd()

	vimTypeKeys(a, "<esc>")
	if a.mode != ModeComposeNormal {
		t.Fatalf("Esc with text: mode = %v, want COMPOSE", a.mode)
	}
	vimTypeKeys(a, "k", "dd")
	if got := a.compose.Value(); got != "one\nthree" {
		t.Fatalf("after kdd: %q, want %q", got, "one\nthree")
	}
	vimTypeKeys(a, "u")
	if got := a.compose.Value(); got != "one\ntwo\nthree" {
		t.Fatalf("after u: %q", got)
	}
	vimTypeKeys(a, "<esc>")
	if a.mode != ModeNormal {
		t.Fatalf("second Esc: mode = %v, want NORMAL", a.mode)
	}
}

func TestComposeNormal_EscOnEmptyComposerLeaves(t *testing.T) {
	a := vimApp(t)
	vimTypeKeys(a, "<esc>")
	if a.mode != ModeNormal {
		t.Fatalf("Esc on empty composer: mode = %v, want NORMAL", a.mode)
	}
}

func TestComposeNormal_OffKeepsSlkEsc(t *testing.T) {
	a := newTestApp(t, insertOpts()...)
	vimTypeKeys(a, "i", "hello", "<esc>")
	if a.mode != ModeNormal {
		t.Fatalf("vim_mode off: mode = %v, want NORMAL", a.mode)
	}
}

func TestComposeNormal_InsertCommandsReturnToInsert(t *testing.T) {
	a := vimApp(t)
	vimTypeKeys(a, "foo bar", "<esc>", "0", "cw")
	if a.mode != ModeInsert {
		t.Fatalf("cw: mode = %v, want INSERT", a.mode)
	}
	vimTypeKeys(a, "baz", "<esc>")
	if got := a.compose.Value(); got != "baz bar" {
		t.Fatalf("cw + baz = %q, want %q", got, "baz bar")
	}
	if a.mode != ModeComposeNormal {
		t.Fatalf("mode = %v, want COMPOSE", a.mode)
	}
}

func TestComposeNormal_PendingEscCancelsCommandOnly(t *testing.T) {
	a := vimApp(t)
	vimTypeKeys(a, "abc", "<esc>", "d", "<esc>")
	if a.mode != ModeComposeNormal {
		t.Fatalf("Esc after d: mode = %v, want COMPOSE (cancels the operator)", a.mode)
	}
	vimTypeKeys(a, "x")
	if got := a.compose.Value(); got != "ab" {
		t.Fatalf("x after cancelled d = %q, want ab", got)
	}
}

func TestComposeNormal_EnterSends(t *testing.T) {
	a := vimApp(t)
	cmd := vimTypeKeys(a, "hello", "<esc>", "<cr>")
	if cmd == nil {
		t.Fatal("Enter: cmd = nil, want a send")
	}
	msg, ok := cmd().(SendMessageMsg)
	if !ok || msg.Text != "hello" || msg.ChannelID != "C1" {
		t.Fatalf("Enter sent %#v", cmd())
	}
	if a.mode != ModeNormal || a.compose.Value() != "" {
		t.Fatalf("after send: mode %v, value %q", a.mode, a.compose.Value())
	}
}

func TestComposeNormal_EditEscStopsInNormalThenCancels(t *testing.T) {
	a := vimApp(t)
	beginEdit(a, PanelMessages, "stashed draft")(t, a)
	a.compose.SetValue("edited text")

	vimTypeKeys(a, "<esc>")
	if a.mode != ModeComposeNormal || !a.editing.IsActive() {
		t.Fatalf("first Esc: mode %v, editing %v; want COMPOSE, still editing", a.mode, a.editing.IsActive())
	}
	vimTypeKeys(a, "<esc>")
	if a.editing.IsActive() || a.mode != ModeNormal {
		t.Fatalf("second Esc: mode %v, editing %v; want NORMAL, edit cancelled", a.mode, a.editing.IsActive())
	}
	if got := a.compose.Value(); got != "stashed draft" {
		t.Fatalf("cancel restored %q, want the stashed draft", got)
	}
}

func TestComposeNormal_TargetsThreadComposer(t *testing.T) {
	a := vimApp(t)
	a.focusedPanel = PanelThread
	a.threadVisible = true
	_ = a.threadCompose.Focus()
	a.compose.SetValue("channel")
	vimTypeKeys(a, "reply", "<esc>", "x")
	if got := a.threadCompose.Value(); got != "repl" {
		t.Fatalf("thread compose = %q, want repl", got)
	}
	if got := a.compose.Value(); got != "channel" {
		t.Fatalf("channel compose touched: %q", got)
	}
}

func TestComposeNormal_ViewKeepsComposerFocused(t *testing.T) {
	a := vimApp(t)
	vimTypeKeys(a, "abc", "<esc>")
	if !a.mode.composing() {
		t.Fatal("ModeComposeNormal must count as composing for the views")
	}
	if ModeComposeNormal.String() != "COMPOSE" {
		t.Fatalf("status label = %q", ModeComposeNormal.String())
	}
}

// A dialog that arrives while the user is in vi normal mode in a
// non-empty composer waits, as it does in insert mode, and the second
// Esc (back to navigation) opens it.
func TestComposeNormal_DialogWaitsThenOpensOnLeave(t *testing.T) {
	a, _ := actionApp(t, nil)
	a.SetComposeVimMode(true)
	a.SetMode(ModeInsert)
	a.compose.SetValue("half a thought")
	pressKey(t, a, keyCode(tea.KeyEscape)) // to vi normal mode
	if a.mode != ModeComposeNormal {
		t.Fatalf("mode = %v, want ModeComposeNormal", a.mode)
	}

	arrive(t, a, mentionEphemeral(ephTS))
	if a.mode != ModeComposeNormal || a.confirmPrompt.IsVisible() {
		t.Fatal("the dialog must not interrupt vi editing")
	}

	pressKey(t, a, keyCode(tea.KeyEscape)) // leave the composer
	if !dialogShows(a, "[2] Dismiss") {
		t.Error("leaving vi normal mode should open the waiting dialog")
	}
	if a.compose.Value() != "half a thought" {
		t.Error("the draft must survive")
	}
}

// A terminal (bracketed) paste in compose-normal goes in before the
// cursor and stays in normal mode, as in vim; u undoes it in one step.
func TestComposeNormal_PasteInsertsAndStays(t *testing.T) {
	a := vimApp(t)
	a.compose.SetValue("ab")
	a.compose.MoveCursorToEnd()
	vimTypeKeys(a, "<esc>", "0") // COMPOSE, cursor on "a"
	if a.mode != ModeComposeNormal {
		t.Fatalf("precondition: mode = %v, want COMPOSE", a.mode)
	}

	a.Update(tea.PasteMsg{Content: "XY"})
	if got := a.compose.Value(); got != "XYab" {
		t.Fatalf("paste in COMPOSE: %q, want XYab", got)
	}
	if a.mode != ModeComposeNormal {
		t.Fatalf("paste left mode %v, want COMPOSE", a.mode)
	}
	vimTypeKeys(a, "u")
	if got := a.compose.Value(); got != "ab" {
		t.Fatalf("u after paste: %q, want ab", got)
	}
}

// A partly typed vi command does not survive leaving compose-normal:
// a pending d, then a middle-click on the composer (which enters insert
// mode), then Esc back to COMPOSE, and w only moves.
func TestComposeNormal_LeavingDropsPendingCommand(t *testing.T) {
	a := clipboardApp(t, "", insertOpts()...)
	a.SetComposeVimMode(true)
	a.handleKey(keyPress('i'))
	a.compose.SetValue("one two")
	a.compose.MoveCursorToEnd()
	vimTypeKeys(a, "<esc>", "0", "d") // COMPOSE, "d" pending
	if !a.compose.VimPending() {
		t.Fatal("precondition: d should be pending")
	}

	x, y := middleClickPoint(t, a)
	a.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseMiddle})
	if a.mode != ModeInsert {
		t.Fatalf("middle-click: mode = %v, want INSERT", a.mode)
	}
	if a.compose.VimPending() {
		t.Fatal("leaving COMPOSE must drop the pending d")
	}

	vimTypeKeys(a, "<esc>", "0", "w")
	if got := a.compose.Value(); got != "one two" {
		t.Fatalf("w after the click deleted text: %q", got)
	}
}

// A paste ends a partly typed vi command: d, paste, w only moves.
func TestComposeNormal_PasteDropsPendingCommand(t *testing.T) {
	a := vimApp(t)
	a.compose.SetValue("one two")
	a.compose.MoveCursorToEnd()
	vimTypeKeys(a, "<esc>", "0", "d") // COMPOSE, "d" pending
	if !a.compose.VimPending() {
		t.Fatal("precondition: d should be pending")
	}
	a.Update(tea.PasteMsg{Content: "XY"})
	if a.compose.VimPending() {
		t.Fatal("the paste must drop the pending d")
	}
	vimTypeKeys(a, "w")
	if got := a.compose.Value(); got != "XYone two" {
		t.Fatalf("w after the paste: %q, want XYone two", got)
	}
}
