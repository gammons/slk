package appview

import (
	"strings"
	"testing"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ui/messages"
	blockkit "github.com/gammons/slk/internal/ui/messages/blockkit"
)

func formView() *core.AppView {
	return &core.AppView{
		ViewID: "V1", TeamID: "T1", ServiceID: "B1", Title: "Form",
		SubmitLabel: "Submit",
		Blocks: []blockkit.Block{
			blockkit.InputBlock{BlockID: "b1", ActionID: "a1", Label: "Justification", ElementKind: "plain_text_input", Multiline: true, Value: "existing"},
			blockkit.InputBlock{BlockID: "b2", ActionID: "a2", Label: "Title", ElementKind: "plain_text_input"},
		},
	}
}

// The view's input fields are collected on SetView, seeded from the
// fields' initial values.
func TestSetViewSeedsInputs(t *testing.T) {
	m := New()
	m.SetView(formView())
	if m.InputCount() != 2 {
		t.Fatalf("inputs = %d, want 2", m.InputCount())
	}
	if got := m.InputText(0); got != "existing" {
		t.Errorf("text = %q, want the initial value", got)
	}
}

// Editing types into a field, keeps newlines in a multiline field, and
// produces the submission state values[block_id][action_id].
func TestEditAndInputState(t *testing.T) {
	m := New()
	m.SetView(formView())
	m.BeginEdit(0) // the multiline field
	m.TypeIntoEdit("h")
	m.TypeIntoEdit("i")
	if got := m.InputText(0); got != "existinghi" {
		t.Fatalf("text = %q, want existinghi", got)
	}
	m.TypeIntoEdit("enter") // multiline: newline
	if got := m.InputText(0); got != "existinghi\n" {
		t.Fatalf("text = %q, want hi\\n", got)
	}

	st := m.InputState()
	if st["b1"]["a1"].Value != "existinghi\n" || st["b1"]["a1"].Type != "plain_text_input" {
		t.Errorf("state[b1][a1] = %+v", st["b1"]["a1"])
	}
	if st["b2"]["a2"].Value != "" {
		t.Errorf("state[b2][a2] = %+v, want the untouched initial value", st["b2"]["a2"])
	}

	m.StopEdit()
	if m.EditingInput() != -1 {
		t.Error("editing input did not stop")
	}
}

// A single-line field takes no newline from enter; the caller submits.
func TestSingleLineEditEnterDoesNotNewline(t *testing.T) {
	m := New()
	m.SetView(formView())
	m.BeginEdit(1)
	if m.TypeIntoEdit("enter") {
		t.Error("enter applied to a single-line field")
	}
}

// A view refresh while a field is edited must keep the edit on the
// same field and a valid index into the editable inputs, even when a
// non-editable input (a select) sits before it in the block list.
func TestRefreshKeepsEditOnValidInput(t *testing.T) {
	m := New()
	v := formView()
	v.ViewID = "V7"
	v.Blocks = []blockkit.Block{
		blockkit.InputBlock{BlockID: "sel", Label: "When", ElementKind: "static_select"},
		blockkit.InputBlock{BlockID: "b1", ActionID: "a1", Label: "Reason", ElementKind: "plain_text_input"},
	}
	m.SetView(v)
	m.BeginEdit(0) // the only editable field
	m.TypeIntoEdit("h")
	m.TypeIntoEdit("i")
	// The app re-delivers the view while it is being edited.
	m.SetView(v)
	if m.EditingInput() != 0 {
		t.Fatalf("editing = %d, want 0", m.EditingInput())
	}
	// This typed into the restored field without panicking.
	m.TypeIntoEdit("!")
	if got := m.InputText(0); got != "hi!" {
		t.Errorf("text = %q, want hi! (kept across the refresh)", got)
	}
}

// Typed text never crosses into another dialog of the same app: the
// fields are keyed by the view too, not just the block and action ids.
func TestTypedTextIsPerView(t *testing.T) {
	m := New()
	v1 := formView()
	v1.ViewID = "V1"
	v1.TeamID, v1.AppID = "T1", "B1"
	v1.Blocks = []blockkit.Block{
		blockkit.InputBlock{BlockID: "b1", ActionID: "a1", Label: "Q", ElementKind: "plain_text_input"},
	}
	m.SetView(v1)
	m.BeginEdit(0)
	for _, k := range "secret" {
		m.TypeIntoEdit(string(k))
	}

	v2 := formView()
	v2.ViewID = "V2"
	v2.TeamID, v2.AppID = "T1", "B1" // the same app, a different dialog
	v2.Blocks = v1.Blocks
	m.SetView(v2)
	if got := m.InputText(0); got != "" {
		t.Errorf("text = %q, want empty: another dialog must not inherit it", got)
	}
	// A re-delivery of the same view keeps what was typed on it.
	m.BeginEdit(0)
	for _, k := range "other" {
		m.TypeIntoEdit(string(k))
	}
	m.SetView(v2)
	if got := m.InputText(0); got != "other" {
		t.Errorf("text = %q, want other kept on a re-delivery of the same view", got)
	}
}

// Clicking the placeholder of an empty field puts the cursor at the
// start, never past the end of the empty answer: the placeholder's
// runes are not the field's text.
func TestClickPlaceholderStaysInEmptyText(t *testing.T) {
	text := ""
	rows := []string{"Say something"}
	if got := blockkit.InputCursorFromCell(text, rows, 0, 3); got != 0 {
		t.Errorf("click col 3 = %d, want 0 (clamped to the empty text)", got)
	}
	if got := blockkit.InputCursorFromCell(text, rows, 0, 1<<30); got != 0 {
		t.Errorf("click far right = %d, want 0", got)
	}
}

// The cursor moves within a field: arrows, home and end move it, and
// typing inserts at it rather than only at the end.
func TestEditCursorMovement(t *testing.T) {
	m := New()
	m.SetView(formView())
	m.BeginEdit(0) // the multiline field, value "existing"
	m.CursorHome()
	m.TypeIntoEdit("X")
	if got := m.InputText(0); got != "Xexisting" {
		t.Fatalf("text = %q, want Xexisting", got)
	}
	m.CursorEnd()
	m.TypeIntoEdit("Y")
	if got := m.InputText(0); got != "XexistingY" {
		t.Fatalf("text = %q, want XexistingY", got)
	}
	m.CursorLeft()
	m.CursorLeft()
	m.TypeIntoEdit("Z")
	if got := m.InputText(0); got != "XexistinZgY" {
		t.Fatalf("text = %q, want XexistinZgY", got)
	}
	m.DeleteAtCursor() // deletes the g at the cursor
	if got := m.InputText(0); got != "XexistinZY" {
		t.Fatalf("text = %q, want XexistinZY", got)
	}
	m.CursorLeft()
	m.TypeIntoEdit("backspace") // deletes before the cursor
	if got := m.InputText(0); got != "XexistiZY" {
		t.Fatalf("text = %q, want XexistiZY", got)
	}
}

// Clicking a wrapped value row maps through the rows the wrap actually
// produced: the space the wrap drops at a break must not shift the
// cursor, so typing lands where the cursor is drawn. Vertical arrows
// move the cursor between the wrapped rows of a multiline field.
func TestCursorMappingOnWrappedRows(t *testing.T) {
	text := "hello world again"
	rows := []string{"hello", "world", "again"} // what WordWrap produces

	// Clicking the first cell of the second row is the w, not the
	// dropped space before it.
	if got := blockkit.InputCursorFromCell(text, rows, 1, 0); got != 6 {
		t.Errorf("click row 1 col 0 = %d, want 6 (the w)", got)
	}
	// A cursor on the dropped space (index 5) is drawn at the end of
	// the previous row, where typing there lands.
	if row, _, ok := blockkit.InputCursorCell(text, rows, 5); ok || row != 0 {
		t.Errorf("cursor 5 -> row %d ok %v, want the trailing block on row 0", row, ok)
	}
	// The end of the first row: the cursor sits on its last rune.
	if got := blockkit.InputCursorFromCell(text, rows, 0, 1<<30); got != 5 {
		t.Errorf("click past row 0 = %d, want 5", got)
	}
}

// Clicking a wrapped multiline field in the appview puts the cursor
// where the click landed, on the row the wrap drew.
func TestClickCursorOnRenderedWrappedField(t *testing.T) {
	m := New()
	v := formView()
	v.ViewID = "V9"
	v.Blocks = []blockkit.Block{
		blockkit.InputBlock{BlockID: "b1", ActionID: "a1", Label: "Long", ElementKind: "plain_text_input",
			Value: "alpha beta gamma delta epsilon zeta eta theta iota kappa lambda mu"},
	}
	m.SetView(v)
	ctx := blockkit.Context{WrapText: func(s string, w int) string {
		return messages.WordWrap(s, w)
	}}
	m.View(60, 30, ctx)
	if len(m.inputValueRows) != 1 {
		t.Fatalf("value rows = %q, want the field collected", m.inputValueRows)
	}
	rows := m.inputValueRows[0]
	if len(rows) < 2 {
		t.Fatalf("rows = %q, want the value wrapped", rows)
	}
	// Click the first cell of the second wrapped row.
	orig := m.InputText(0)
	wantAt := blockkit.InputCursorFromCell(orig, rows, 1, 0)
	m.ClickInput(m.lastLeftPad+2, m.lastBodyTop+m.inputRows[0]+2+m.yOffset)
	m.TypeIntoEdit("X")
	got := m.InputText(0)
	// X sits at the start of the second wrapped row (wherever the wrap
	// broke for this width), after the space the wrap dropped, not
	// before it.
	if idx := strings.Index(got, "X"); idx != wantAt {
		t.Errorf("X at %d, want %d (the start of row %q)", idx, wantAt, rows[1])
	}
}

// Up and down move the cursor between the lines of a multiline field.
func TestCursorUpDownMultiline(t *testing.T) {
	m := New()
	v := formView()
	v.ViewID = "V8"
	v.Blocks = []blockkit.Block{
		blockkit.InputBlock{BlockID: "b1", ActionID: "a1", Label: "Notes", ElementKind: "plain_text_input",
			Multiline: true, Value: "first line\nsecond line"},
	}
	m.SetView(v)
	ctx := blockkit.Context{WrapText: func(s string, w int) string {
		return messages.WordWrap(s, w)
	}}
	m.View(60, 30, ctx)
	m.BeginEdit(0)
	m.CursorEnd()
	m.CursorUp() // to the end of the first line
	m.TypeIntoEdit("!")
	if got := m.InputText(0); got != "first line!\nsecond line" {
		t.Errorf("text = %q, want the ! at the first line's end", got)
	}
	m.View(60, 30, ctx) // refresh the value rows the cursor moves over
	m.CursorDown()
	m.TypeIntoEdit("?")
	if got := m.InputText(0); got != "first line!\nsecond line?" {
		t.Errorf("text = %q, want the ? on the second line", got)
	}
}

// A number field (a modal's number_input) is editable like a text one
// and submits its own element type.
func TestNumberInputSubmitsOwnKind(t *testing.T) {
	m := New()
	v := formView()
	v.Blocks = append(v.Blocks, blockkit.InputBlock{
		BlockID: "b3", ActionID: "a3", Label: "Amount",
		ElementKind: "number_input", Value: "600",
	})
	m.SetView(v)
	if m.InputCount() != 3 {
		t.Fatalf("inputs = %d, want the number field editable too", m.InputCount())
	}
	m.BeginEdit(2)
	m.TypeIntoEdit("5")
	st := m.InputState()
	got := st["b3"]["a3"]
	if got.Type != "number_input" || got.Value != "6005" {
		t.Errorf("state[b3][a3] = %+v, want number_input 6005", got)
	}
}

// Typing survives a re-shown view (a submit answered with field errors
// re-installs it), and the editing state resets for a different view.
func TestSetViewKeepsTypedTextForSameField(t *testing.T) {
	m := New()
	m.SetView(formView())
	m.BeginEdit(0)
	m.TypeIntoEdit("x")

	m.SetView(formView()) // same view ids
	if got := m.InputText(0); got != "existingx" {
		t.Errorf("typed text = %q, want it kept across the re-show", got)
	}
	if got := m.EditingInput(); got != 0 {
		t.Errorf("editing = %d, want the re-show to keep the field being edited", got)
	}
	m.TypeIntoEdit("y")
	if got := m.InputText(0); got != "existingxy" {
		t.Errorf("text = %q, want typing to continue across the re-show", got)
	}

	m.SetView(&core.AppView{ViewID: "V2", SubmitLabel: "S"})
	if m.InputCount() != 0 {
		t.Error("a different view kept the old fields")
	}
}

// The footer advertises the edit and submit keys when the view has
// inputs.
func TestFooterHintsInputs(t *testing.T) {
	m := New()
	m.SetView(formView())
	got := m.footer(m.view)
	for _, want := range []string{"i edit", "enter submit", "esc close"} {
		if !contains(got, want) {
			t.Errorf("footer %q lacks %q", got, want)
		}
	}
}

// A submit-only view (no editable fields, a submit label) advertises
// the enter key that finishes it.
func TestSubmitOnlyViewShowsEnterHint(t *testing.T) {
	m := New()
	v := formView()
	v.ViewID = "V5"
	v.SubmitLabel = "Share"
	v.Blocks = []blockkit.Block{
		blockkit.SectionBlock{Text: "Pick a GIF below"},
	}
	m.SetView(v)
	got := m.footer(v)
	if !contains(got, "enter submit") {
		t.Errorf("footer = %q, want the enter submit hint", got)
	}
	if contains(got, "i edit") {
		t.Errorf("footer = %q, no editable fields to edit", got)
	}
}

// A click on text after the last field's value selects it instead of
// starting an edit: the field's hit region ends at its value rows.
func TestClickPastLastFieldSelects(t *testing.T) {
	m := New()
	v := formView()
	v.ViewID = "V6"
	v.SubmitLabel = "Submit"
	v.Blocks = []blockkit.Block{
		blockkit.InputBlock{BlockID: "b1", ActionID: "a1", Label: "Reason", ElementKind: "plain_text_input", Value: "answer"},
		blockkit.SectionBlock{Text: "Trailing instructions: read them, select them, copy them."},
	}
	m.SetView(v)
	ctx := blockkit.Context{WrapText: func(s string, w int) string {
		return messages.WordWrap(s, w)
	}}
	m.View(60, 30, ctx)
	// Find the trailing section's body row, then click it where the
	// box would place it.
	var bodyRow int
	for i, line := range m.plain {
		if strings.Contains(line.Text, "Trailing instructions") {
			bodyRow = i
			break
		}
	}
	if bodyRow == 0 {
		t.Fatal("trailing section not found in the rendered lines")
	}
	clickRow := m.lastBodyTop + bodyRow - m.yOffset
	if _, ok := m.HitInput(clickRow); ok {
		t.Errorf("row %d hit an input, want the trailing section selectable", clickRow)
	}
	// A click on the field's own value row still edits it.
	fieldRow := m.lastBodyTop + m.inputRows[0] - m.yOffset
	if _, ok := m.HitInput(fieldRow); !ok {
		t.Errorf("row %d did not hit the field", fieldRow)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
