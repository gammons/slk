package cache

import (
	"path/filepath"
	"testing"
)

// No workspaces row is created: the refresh can finish before it exists.
func TestClientBuild_PerWorkspaceSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.db")
	db, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []struct{ team, ts string }{
		{"T1", "1111111111"}, {"T2", "2222222222"}, {"T1", "1785403654"},
	} {
		if err := db.SetClientBuild(s.team, s.ts); err != nil {
			t.Fatalf("SetClientBuild(%s): %v", s.team, err)
		}
	}
	db.Close()

	db, err = New(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for team, want := range map[string]string{"T1": "1785403654", "T2": "2222222222", "T9": ""} {
		if got, err := db.ClientBuild(team); err != nil || got != want {
			t.Errorf("ClientBuild(%s) = %q, %v; want %q", team, got, err, want)
		}
	}
}
