package main

import (
	"errors"
	"testing"
	"time"
)

func TestFoldedSections_LastStateIsThereOnTheNextStart(t *testing.T) {
	db := newTestDB(t)
	f := newFoldedSections(db, false)
	for range 20 {
		f.save("L1", false)
		f.save("L1", true)
	}
	f.flush()

	if got := newFoldedSections(db, false).load(); !got["L1"] {
		t.Errorf("folded = %v on the next start, want L1 folded", got)
	}
}

// start_collapsed promises that every section starts collapsed, so a
// section the user expanded is collapsed again on the next start.
func TestFoldedSections_StartCollapsedForgets(t *testing.T) {
	db := newTestDB(t)
	f := newFoldedSections(db, false)
	f.save("L1", false)
	f.flush()

	f = newFoldedSections(db, true)
	if got := f.load(); got != nil {
		t.Errorf("folded = %v with start_collapsed, want nothing restored", got)
	}
	f.save("L1", true)
	f.flush()
	if got, _ := db.SectionsCollapsed(); got["L1"] {
		t.Error("a toggle was saved with start_collapsed on")
	}
}

type stuckSectionStore struct{ release chan struct{} }

func (s stuckSectionStore) SectionsCollapsed() (map[string]bool, error) { return nil, nil }
func (s stuckSectionStore) SetSectionCollapsed(string, bool) error {
	<-s.release
	return errors.New("database is locked")
}

// save runs in the key handler, and another workspace connecting can hold
// the database for seconds.
func TestFoldedSections_SaveDoesNotWaitForTheDatabase(t *testing.T) {
	store := stuckSectionStore{release: make(chan struct{})}
	f := newFoldedSections(store, false)
	returned := make(chan struct{})
	go func() {
		f.save("L1", true)
		f.save("L2", true)
		close(returned)
	}()

	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Error("save is waiting for the database")
	}
	close(store.release)
	f.flush()
}
