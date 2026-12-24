package main

import (
	"log"
	"sync"
)

// sectionStore is the part of cache.DB that keeps folded sections.
type sectionStore interface {
	SectionsCollapsed() (map[string]bool, error)
	SetSectionCollapsed(section string, collapsed bool) error
}

// foldedSections keeps which sidebar sections the user folded or unfolded
// from one session to the next. With [sidebar] start_collapsed it keeps
// nothing: that option starts every section collapsed whatever the last
// session did.
type foldedSections struct {
	store   sectionStore
	off     bool
	writing sync.Mutex // held while the store is written

	mu      sync.Mutex
	pending map[string]bool // toggled, not written yet
}

func newFoldedSections(store sectionStore, startCollapsed bool) *foldedSections {
	return &foldedSections{store: store, off: startCollapsed, pending: map[string]bool{}}
}

// load returns the saved sections.
func (f *foldedSections) load() map[string]bool {
	if f.off {
		return nil
	}
	folded, err := f.store.SectionsCollapsed()
	if err != nil {
		log.Printf("Warning: %v", err)
	}
	return folded
}

// save records a toggle. It runs on the UI loop, so the write happens in
// the background: another workspace's sync can hold the database.
func (f *foldedSections) save(section string, folded bool) {
	if f.off {
		return
	}
	f.mu.Lock()
	f.pending[section] = folded
	f.mu.Unlock()
	go f.flush()
}

// flush writes what is pending. Call it before closing the store. Each
// call takes the newest state of every section, so it does not matter in
// which order the background calls run.
func (f *foldedSections) flush() {
	f.writing.Lock()
	defer f.writing.Unlock()
	f.mu.Lock()
	pending := f.pending
	f.pending = map[string]bool{}
	f.mu.Unlock()
	for section, folded := range pending {
		if err := f.store.SetSectionCollapsed(section, folded); err != nil {
			log.Printf("Warning: %v", err)
		}
	}
}
