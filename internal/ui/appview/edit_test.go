package appview

import (
	"testing"

	"github.com/gammons/slk/internal/core"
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

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
