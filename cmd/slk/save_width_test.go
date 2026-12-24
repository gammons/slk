package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gammons/slk/internal/config"
)

// TestSaveWorkspaceWidth_KeysAreIndependent: the sidebar and thread widths
// share a workspace block; saving one must leave the other, and the rest
// of the file, alone.
func TestSaveWorkspaceWidth_KeysAreIndependent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	seed := "# Acme\n[workspaces.acme]\nteam_id = \"T04T4TH8W\"\ntheme = \"nord\"\n\n[sidebar]\nmouse_resize = true\n"
	if err := os.WriteFile(path, []byte(seed), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, s := range []struct {
		key   string
		width int
	}{{sidebarWidthKey, 28}, {threadWidthKey, 60}, {sidebarWidthKey, 33}, {threadWidthKey, 95}} {
		if err := saveWorkspaceWidth(path, "acme", "T04T4TH8W", "Acme", s.key, s.width); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	ws, _ := cfg.WorkspaceByTeamID("T04T4TH8W")
	if ws.SidebarWidth != 33 || ws.ThreadWidth != 95 || ws.Theme != "nord" || !cfg.Sidebar.MouseResize {
		t.Errorf("after saving both widths: %+v, mouse_resize %v", ws, cfg.Sidebar.MouseResize)
	}
}

func TestWorkspaceConfigStore_SaveThreadWidth(t *testing.T) {
	s := newWorkspaceConfigStore(config.Config{Workspaces: map[string]config.Workspace{
		"acme": {TeamID: "T1", SidebarWidth: 28},
	}})
	if key := s.SaveThreadWidth("T1", 60); key != "acme" {
		t.Errorf("TOML key %q, want acme", key)
	}
	snap := s.Snapshot()
	if got := snap.ThreadWidth("T1"); got != 60 {
		t.Errorf("thread width %d, want 60", got)
	}
	if got := snap.ResolveWidth("T1"); got != 28 {
		t.Errorf("sidebar width %d, want 28", got)
	}
	if got := snap.ThreadWidth("T2"); got != 0 {
		t.Errorf("unknown workspace's thread width %d, want 0 (automatic)", got)
	}
}

// TestSaveWorkspace_FindsKeysPastABlankLine: a blank line does not end a
// TOML table. A saver that stopped there added the key a second time, and
// the file no longer loaded.
func TestSaveWorkspace_FindsKeysPastABlankLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	seed := "[workspaces.acme]\nteam_id = \"T04T4TH8W\"\n\nthread_width = 60\nsidebar_width = 28\n" +
		"theme = \"nord\"\nversion_ts = \"1\"\n\n[workspaces.other]\nteam_id = \"T0999ZZZZ\"\nthread_width = 70\n"
	if err := os.WriteFile(path, []byte(seed), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, s := range []struct {
		name string
		save func() error
	}{
		{"thread width", func() error { return saveWorkspaceWidth(path, "acme", "T04T4TH8W", "Acme", threadWidthKey, 95) }},
		{"sidebar width", func() error { return saveWorkspaceWidth(path, "acme", "T04T4TH8W", "Acme", sidebarWidthKey, 33) }},
		{"theme", func() error { return saveWorkspaceTheme(path, "acme", "T04T4TH8W", "Acme", "dracula") }},
		{"version_ts", func() error { return saveWorkspaceVersionTS(path, "acme", "T04T4TH8W", "Acme", "2") }},
	} {
		if err := s.save(); err != nil {
			t.Fatalf("save %s: %v", s.name, err)
		}
		if _, err := config.Load(path); err != nil {
			t.Errorf("config after saving the %s: %v", s.name, err)
		}
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	ws, _ := cfg.WorkspaceByTeamID("T04T4TH8W")
	if ws.ThreadWidth != 95 || ws.SidebarWidth != 33 || ws.Theme != "dracula" || ws.VersionTS != "2" {
		t.Errorf("after saving: %+v", ws)
	}
	if other, _ := cfg.WorkspaceByTeamID("T0999ZZZZ"); other.ThreadWidth != 70 {
		t.Errorf("another workspace's thread width became %d", other.ThreadWidth)
	}
}
