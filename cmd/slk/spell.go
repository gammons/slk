package main

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/config"
	"github.com/gammons/slk/internal/debuglog"
	"github.com/gammons/slk/internal/spell"
	"github.com/gammons/slk/internal/ui"
)

// spellLoadLimit is how long a dictionary may take to load. The slowest
// one tried took under a second; one that needs this long is broken.
const spellLoadLimit = 10 * time.Second

// spellLoader is spell.Load.
type spellLoader func(language, wordFile string) (c *spell.Checker, wordErr, err error)

// startSpellcheck loads the composer's spellchecker in the background, if
// c turns it on, and hands it to the App through send. wordFile lists the
// user's own words. Whatever goes wrong is shown to the user and leaves
// slk without spellcheck, or without the user's words.
func startSpellcheck(c config.Compose, wordFile string, load spellLoader, send func(tea.Msg)) {
	if !c.Spellcheck {
		return
	}
	problem := func(text string) {
		debuglog.General("spellcheck: %s", text)
		send(ui.SpellProblemMsg{Text: text})
	}

	type loaded struct {
		checker      *spell.Checker
		wordErr, err error
	}
	go func() {
		if len(c.SpellcheckLanguages) != 1 {
			problem("Spellcheck is off: only one language is supported for now")
			return
		}
		language := c.SpellcheckLanguages[0]

		done := make(chan loaded, 1)
		go func() {
			checker, wordErr, err := load(language, wordFile)
			done <- loaded{checker, wordErr, err}
		}()
		select {
		case l := <-done:
			if l.err != nil {
				problem("Spellcheck is off: " + l.err.Error())
				return
			}
			send(ui.SpellReadyMsg{
				Service: spell.NewAsync(l.checker.Spell, func() { send(ui.SpellCheckedMsg{}) }),
				Plain:   c.SpellcheckUnderline == "plain",
			})
			if l.wordErr != nil {
				problem("Couldn't read dictionary.txt: " + l.wordErr.Error())
			}
		case <-time.After(spellLoadLimit):
			problem("Spellcheck is off: the " + language + " dictionary took too long to load")
		}
	}()
}
