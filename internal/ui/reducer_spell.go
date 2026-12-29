// internal/ui/reducer_spell.go
//
// Spelling reducer for App.Update:
//
//	SpellReadyMsg   - the dictionary is loaded. Both composers start
//	                  underlining misspelled words.
//	SpellCheckedMsg - words drawn earlier have been checked since.
//	                  Handling any message redraws, which is all it needs.
//	SpellProblemMsg - spellcheck, or the user's word file, can't be used.
//	                  A toast, once the loading overlay is gone.
package ui

import (
	"time"

	tea "charm.land/bubbletea/v2"
)

var reduceSpell reducerFunc = func(a *App, msg tea.Msg) (tea.Cmd, bool) {
	switch m := msg.(type) {
	case SpellReadyMsg:
		a.compose.SetSpelling(m.Service, m.Plain)
		a.threadCompose.SetSpelling(m.Service, m.Plain)
		return nil, true
	case SpellCheckedMsg:
		return nil, true
	case SpellProblemMsg:
		if a.bootstrap.IsLoading() {
			return tea.Tick(time.Second, func(time.Time) tea.Msg { return m }), true
		}
		return toastWithClear(a, m.Text, 6*time.Second), true
	}
	return nil, false
}
