package spell

import (
	"sync"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/memcache"
)

// answerLimit bounds the remembered words. It is well above what the
// longest message holds, so drawing one never evicts its own words.
const answerLimit = 50_000

// Async answers whether words are misspelled from memory, and checks the
// ones it has not seen on a goroutine of its own: one word can take tens
// of milliseconds in some languages, too long to wait for while drawing.
type Async struct {
	spell   func(string) bool
	checked func()

	answers *memcache.Cache[string, bool] // word -> misspelled

	mu sync.Mutex
	// waiting holds the words not answered yet, queue those of them the
	// worker has not taken.
	waiting map[string]bool
	queue   []string
	working bool
}

var _ core.SpellService = (*Async)(nil)

// NewAsync returns an Async that checks words with spell, one at a time,
// and calls checked from its goroutine whenever there are new answers.
func NewAsync(spell func(string) bool, checked func()) *Async {
	return &Async{
		spell:   spell,
		checked: checked,
		answers: memcache.New[string, bool](answerLimit),
		waiting: map[string]bool{},
	}
}

// Misspelled reports whether word is known to be misspelled.
func (a *Async) Misspelled(word string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if bad, ok := a.answers.Get(word); ok {
		return bad
	}
	if !a.waiting[word] {
		a.waiting[word] = true
		a.queue = append(a.queue, word)
		if !a.working {
			a.working = true
			go a.work()
		}
	}
	return false
}

// work answers the queued words until there are none left.
func (a *Async) work() {
	for {
		a.mu.Lock()
		words := a.queue
		a.queue = nil
		if len(words) == 0 {
			a.working = false
			a.mu.Unlock()
			return
		}
		a.mu.Unlock()

		for _, w := range words {
			bad := !a.spell(w)
			a.mu.Lock()
			a.answers.Set(w, bad, 1)
			delete(a.waiting, w)
			a.mu.Unlock()
		}
		a.checked()
	}
}
