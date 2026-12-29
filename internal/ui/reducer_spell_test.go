package ui

import (
	"strings"
	"testing"
	"testing/synctest"
)

type fakeSpell map[string]bool

func (f fakeSpell) Misspelled(word string) bool { return f[word] }

func TestSpellReadyReachesBothComposers(t *testing.T) {
	a := newTestApp(t)
	a.compose.SetValue("helo there")
	a.threadCompose.SetValue("helo there")
	a.Update(SpellReadyMsg{Service: fakeSpell{"helo": true}})
	const curly = "4:3"
	if !strings.Contains(a.compose.View(60, false), curly) {
		t.Error("the channel composer does not underline helo")
	}
	if !strings.Contains(a.threadCompose.View(60, false), curly) {
		t.Error("the thread composer does not underline helo")
	}

	a.Update(SpellReadyMsg{Service: fakeSpell{"helo": true}, Plain: true})
	if strings.Contains(a.compose.View(60, false), curly) {
		t.Error("the plain underline is curly")
	}
}

func TestSpellCheckedOnlyRedraws(t *testing.T) {
	a := newTestApp(t)
	cmd, handled := reduceSpell(a, SpellCheckedMsg{})
	if !handled || cmd != nil {
		t.Errorf("handled %v, cmd set %v; want handled without a command", handled, cmd != nil)
	}
}

func TestSpellProblemIsAToast(t *testing.T) {
	a := newTestApp(t)
	a.Update(SpellProblemMsg{Text: "Spellcheck is off: no luck"})
	if got := statusbarText(a); !strings.Contains(got, "Spellcheck is off: no luck") {
		t.Errorf("status bar = %q", got)
	}
}

// The dictionary loads long before the workspaces connect, and a toast
// behind the loading overlay would be gone when it lifts.
func TestSpellProblemWaitsForLoading(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newTestApp(t)
		a.bootstrap.SetWorkspaces([]string{"Acme"})
		problem := SpellProblemMsg{Text: "Spellcheck is off: no luck"}

		cmd, handled := reduceSpell(a, problem)
		if !handled || cmd == nil {
			t.Fatal("the problem was dropped while loading")
		}
		if got := statusbarText(a); strings.Contains(got, "Spellcheck") {
			t.Errorf("shown behind the overlay: %q", got)
		}
		again := cmd()
		if again != problem {
			t.Fatalf("redelivered %#v, want %#v", again, problem)
		}

		a.bootstrap.loading = false
		a.Update(again)
		if got := statusbarText(a); !strings.Contains(got, "Spellcheck is off: no luck") {
			t.Errorf("status bar after loading = %q", got)
		}
	})
}

// The composer is drawn from the App's frame, so new answers must show in
// the next one without the text changing.
func TestSpellingShowsInTheFrame(t *testing.T) {
	a := draftApp(t, 120, 30, "helo there")
	answers := fakeSpell{}
	a.Update(SpellReadyMsg{Service: answers})
	if strings.Contains(a.View().Content, "4:3") {
		t.Fatal("underlined before the word was checked")
	}
	answers["helo"] = true
	a.Update(SpellCheckedMsg{})
	if !strings.Contains(a.View().Content, "4:3") {
		t.Error("the frame does not underline helo once it is checked")
	}
}
