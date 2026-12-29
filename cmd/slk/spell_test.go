package main

import (
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/config"
	"github.com/gammons/slk/internal/spell"
	"github.com/gammons/slk/internal/ui"
)

func TestStartSpellcheck(t *testing.T) {
	english, _, err := spell.Load("en_US", "")
	if err != nil {
		t.Fatal(err)
	}
	loads := func(wordErr, err error) spellLoader {
		return func(string, string) (*spell.Checker, error, error) { return english, wordErr, err }
	}
	fails := func(string, string) (*spell.Checker, error, error) { return nil, nil, errors.New("no luck") }

	for _, tc := range []struct {
		name string
		cfg  config.Compose
		load spellLoader
		want []string
	}{
		{"off", config.Compose{SpellcheckLanguages: []string{"en_US"}}, loads(nil, nil), nil},
		{"curly", config.Compose{Spellcheck: true, SpellcheckLanguages: []string{"en_US"}, SpellcheckUnderline: "curly"},
			loads(nil, nil), []string{"ready plain=false"}},
		{"plain", config.Compose{Spellcheck: true, SpellcheckLanguages: []string{"en_US"}, SpellcheckUnderline: "plain"},
			loads(nil, nil), []string{"ready plain=true"}},
		{"dictionary fails", config.Compose{Spellcheck: true, SpellcheckLanguages: []string{"xx"}},
			fails, []string{"Spellcheck is off: no luck"}},
		{"word file fails", config.Compose{Spellcheck: true, SpellcheckLanguages: []string{"en_US"}},
			loads(errors.New("denied"), nil), []string{"ready plain=false", "Couldn't read dictionary.txt: denied"}},
		{"two languages", config.Compose{Spellcheck: true, SpellcheckLanguages: []string{"en_US", "de_DE"}},
			loads(nil, nil), []string{"Spellcheck is off: only one language is supported for now"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var got []string
				loaded := false
				load := func(language, wordFile string) (*spell.Checker, error, error) {
					loaded = true
					if language != tc.cfg.SpellcheckLanguages[0] || wordFile != "words.txt" {
						t.Errorf("loaded %q with %q", language, wordFile)
					}
					return tc.load(language, wordFile)
				}
				startSpellcheck(tc.cfg, "words.txt", load, func(msg tea.Msg) { got = append(got, spellMsgText(msg)) })
				synctest.Wait()
				if fmt.Sprint(got) != fmt.Sprint(tc.want) {
					t.Errorf("sent %q, want %q", got, tc.want)
				}
				if (tc.name == "off" || tc.name == "two languages") && loaded {
					t.Error("a dictionary was loaded")
				}
			})
		})
	}
}

func spellMsgText(msg tea.Msg) string {
	switch m := msg.(type) {
	case ui.SpellReadyMsg:
		return fmt.Sprintf("ready plain=%v", m.Plain)
	case ui.SpellProblemMsg:
		return m.Text
	}
	return fmt.Sprintf("%T", msg)
}

func TestStartSpellcheckGivesUpOnASlowDictionary(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sent := make(chan string, 10)
		slow := func(string, string) (*spell.Checker, error, error) {
			time.Sleep(time.Minute)
			return &spell.Checker{}, nil, nil
		}
		cfg := config.Compose{Spellcheck: true, SpellcheckLanguages: []string{"tr_TR"}}
		startSpellcheck(cfg, "", slow, func(msg tea.Msg) { sent <- spellMsgText(msg) })
		time.Sleep(9 * time.Second)
		if len(sent) != 0 {
			t.Errorf("sent %q before the limit", <-sent)
		}
		time.Sleep(2 * time.Minute)
		if len(sent) != 1 {
			t.Fatalf("sent %d messages, want 1", len(sent))
		}
		if got, want := <-sent, "Spellcheck is off: the tr_TR dictionary took too long to load"; got != want {
			t.Errorf("sent %q, want %q", got, want)
		}
	})
}

// The service handed over checks for real and asks for a redraw.
func TestStartSpellcheckChecks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var ready ui.SpellReadyMsg
		redraws := 0
		cfg := config.Compose{Spellcheck: true, SpellcheckLanguages: []string{"en_US"}}
		startSpellcheck(cfg, "", spell.Load, func(msg tea.Msg) {
			switch m := msg.(type) {
			case ui.SpellReadyMsg:
				ready = m
			case ui.SpellCheckedMsg:
				redraws++
			}
		})
		synctest.Wait()
		if ready.Service == nil {
			t.Fatal("no service was handed over")
		}
		ready.Service.Misspelled("helo")
		synctest.Wait()
		if !ready.Service.Misspelled("helo") || redraws != 1 {
			t.Errorf("helo misspelled = %v after %d redraws", ready.Service.Misspelled("helo"), redraws)
		}
	})
}
