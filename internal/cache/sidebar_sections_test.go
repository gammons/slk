package cache

import (
	"maps"
	"path/filepath"
	"testing"
)

func TestSectionCollapse_LastStateSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.db")
	db, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	for _, s := range []struct {
		section   string
		collapsed bool
	}{{"L1", true}, {"L2", true}, {"L2", false}} {
		if err := db.SetSectionCollapsed(s.section, s.collapsed); err != nil {
			t.Fatalf("SetSectionCollapsed: %v", err)
		}
	}
	db.Close()

	db, err = New(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer db.Close()
	got, err := db.SectionsCollapsed()
	if err != nil {
		t.Fatalf("SectionsCollapsed: %v", err)
	}
	if want := map[string]bool{"L1": true, "L2": false}; !maps.Equal(got, want) {
		t.Errorf("sections = %v, want %v", got, want)
	}
}
