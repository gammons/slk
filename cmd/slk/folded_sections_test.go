package main

import "testing"

func TestFoldedSections_SavedForTheNextStart(t *testing.T) {
	db := newTestDB(t)
	_, save := foldedSections(db, false)
	save("L1", true)

	folded, _ := foldedSections(db, false)

	if !folded["L1"] {
		t.Errorf("folded = %v on the next start, want L1 folded", folded)
	}
}

// start_collapsed promises that every section starts collapsed, so a
// section the user expanded is collapsed again on the next start.
func TestFoldedSections_StartCollapsedForgets(t *testing.T) {
	db := newTestDB(t)
	_, save := foldedSections(db, false)
	save("L1", false)

	if folded, save := foldedSections(db, true); folded != nil || save != nil {
		t.Errorf("folded = %v, save set = %v with start_collapsed; want neither", folded, save != nil)
	}
}
