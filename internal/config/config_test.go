package config

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestDefaultConfig(t *testing.T) {
	cfg := Default()

	if cfg.Appearance.Theme != "nord" {
		t.Errorf("expected default theme 'nord', got %q", cfg.Appearance.Theme)
	}
	if cfg.Appearance.TimestampFormat != "3:04 PM" {
		t.Errorf("expected default timestamp format '3:04 PM', got %q", cfg.Appearance.TimestampFormat)
	}
	if !cfg.Animations.Enabled {
		t.Error("expected animations enabled by default")
	}
	if !cfg.Notifications.Enabled {
		t.Error("expected notifications enabled by default")
	}
	if !cfg.Notifications.OnMention {
		t.Error("expected on_mention enabled by default")
	}
	if !cfg.Notifications.OnDM {
		t.Error("expected on_dm enabled by default")
	}
	if cfg.Notifications.OnThreadReply {
		t.Error("expected on_thread_reply disabled by default")
	}
	if cfg.Notifications.OnActiveChannel {
		t.Error("expected on_active_channel disabled by default")
	}
	if cfg.Cache.MessageRetentionDays != 30 {
		t.Errorf("expected 30 day retention, got %d", cfg.Cache.MessageRetentionDays)
	}
	if cfg.Cache.MaxDBSizeMB != 500 {
		t.Errorf("expected 500 MB max, got %d", cfg.Cache.MaxDBSizeMB)
	}
	if cfg.General.DownloadDir != "~/Downloads" {
		t.Errorf("expected default download_dir '~/Downloads', got %q", cfg.General.DownloadDir)
	}
}

func TestLoadConfigFromFile(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.toml")
	err := os.WriteFile(configPath, []byte(`
[general]
default_workspace = "myteam"

[appearance]
theme = "light"

[animations]
enabled = false

[cache]
message_retention_days = 7
`), 0644)
	if err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(configPath)
	if err != nil {
		t.Fatal(err)
	}

	if cfg.General.DefaultWorkspace != "myteam" {
		t.Errorf("expected workspace 'myteam', got %q", cfg.General.DefaultWorkspace)
	}
	if cfg.Appearance.Theme != "light" {
		t.Errorf("expected theme 'light', got %q", cfg.Appearance.Theme)
	}
	if cfg.Animations.Enabled {
		t.Error("expected animations disabled")
	}
	// Defaults should fill in unset values
	if cfg.Cache.MaxDBSizeMB != 500 {
		t.Errorf("expected default max_db_size_mb 500, got %d", cfg.Cache.MaxDBSizeMB)
	}
	if cfg.Cache.MessageRetentionDays != 7 {
		t.Errorf("expected 7 day retention, got %d", cfg.Cache.MessageRetentionDays)
	}
}

// TestLoadConfig_DownloadDirExpansion covers Load()'s handling of
// general.download_dir: the default (and any user-supplied "~"-prefixed
// value) is expanded against the real home directory, while an absolute
// path passes through unchanged.
func TestPermalinkDomains(t *testing.T) {
	cfg := loadConfigString(t, `
[workspaces.example]
team_id = "T0123ABCD"
permalink_domains = ["legacy"]
`)
	got := cfg.PermalinkDomains("T0123ABCD")
	if len(got) != 1 || got[0] != "legacy" {
		t.Fatalf("PermalinkDomains(T0123ABCD) = %q, want [legacy]", got)
	}
	got[0] = "mutated"
	if next := cfg.PermalinkDomains("T0123ABCD"); next[0] != "legacy" {
		t.Fatalf("PermalinkDomains returned shared slice: %q", next)
	}
	if got := cfg.PermalinkDomains("missing"); got != nil {
		t.Errorf("PermalinkDomains(missing) = %q, want nil", got)
	}
}

func TestLoadConfig_DownloadDirExpansion(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory available in this environment")
	}

	cases := []struct {
		name     string
		toml     string
		expected string
	}{
		{
			name:     "unset uses default and expands",
			toml:     "",
			expected: filepath.Join(home, "Downloads"),
		},
		{
			name:     "tilde path expands",
			toml:     "[general]\ndownload_dir = \"~/slack-files\"\n",
			expected: filepath.Join(home, "slack-files"),
		},
		{
			name:     "absolute path passes through unchanged",
			toml:     "[general]\ndownload_dir = \"/custom/downloads\"\n",
			expected: "/custom/downloads",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "config.toml")
			if err := os.WriteFile(path, []byte(tc.toml), 0644); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(path)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.General.DownloadDir != tc.expected {
				t.Errorf("expected download_dir %q, got %q", tc.expected, cfg.General.DownloadDir)
			}
		})
	}
}

// TestLoadConfig_DownloadDirFallsBackWhenHomeUnresolvable covers the
// case where "~" expansion can't resolve a home directory (e.g. $HOME
// unset): Load() must fall back to the pre-configurable-directory
// default rather than leaving a literal, unusable "~/..." path.
func TestLoadConfig_DownloadDirFallsBackWhenHomeUnresolvable(t *testing.T) {
	t.Setenv("HOME", "")

	if _, err := os.UserHomeDir(); err == nil {
		t.Skip("os.UserHomeDir() still resolves with HOME unset on this platform")
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte(""), 0644); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}

	expected := filepath.Join(os.TempDir(), "slk-files")
	if cfg.General.DownloadDir != expected {
		t.Errorf("expected fallback download_dir %q, got %q", expected, cfg.General.DownloadDir)
	}
}

func TestThemeParsing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	data := []byte(`
[theme]
primary = "#FF0000"
accent = "#00FF00"
`)
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Theme.Primary != "#FF0000" {
		t.Errorf("expected primary #FF0000, got %q", cfg.Theme.Primary)
	}
	if cfg.Theme.Accent != "#00FF00" {
		t.Errorf("expected accent #00FF00, got %q", cfg.Theme.Accent)
	}
	if cfg.Theme.Background != "" {
		t.Errorf("expected empty background, got %q", cfg.Theme.Background)
	}
}

func TestLoadConfigMissingFile(t *testing.T) {
	cfg, err := Load("/nonexistent/path/config.toml")
	if err != nil {
		t.Fatal("expected no error for missing file, got:", err)
	}
	// Should return defaults
	if cfg.Appearance.Theme != "nord" {
		t.Errorf("expected default theme 'nord', got %q", cfg.Appearance.Theme)
	}
}

func TestConfig_ImageDefaults(t *testing.T) {
	// Loading a missing/empty config file should yield image-related defaults.
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte(""), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Appearance.ImageProtocol != "auto" {
		t.Errorf("expected default image_protocol 'auto', got %q", cfg.Appearance.ImageProtocol)
	}
	if cfg.Appearance.MaxImageRows != 20 {
		t.Errorf("expected default max_image_rows 20, got %d", cfg.Appearance.MaxImageRows)
	}
	if cfg.Cache.MaxImageCacheMB != 200 {
		t.Errorf("expected default max_image_cache_mb 200, got %d", cfg.Cache.MaxImageCacheMB)
	}

	// Default() directly should also yield these values.
	d := Default()
	if d.Appearance.ImageProtocol != "auto" {
		t.Errorf("Default() image_protocol = %q, want 'auto'", d.Appearance.ImageProtocol)
	}
	if d.Appearance.MaxImageRows != 20 {
		t.Errorf("Default() max_image_rows = %d, want 20", d.Appearance.MaxImageRows)
	}
	if d.Cache.MaxImageCacheMB != 200 {
		t.Errorf("Default() max_image_cache_mb = %d, want 200", d.Cache.MaxImageCacheMB)
	}
	if d.Cache.IdentityTTLDays != 7 {
		t.Errorf("Default() identity_ttl_days = %d, want 7", d.Cache.IdentityTTLDays)
	}

	if cfg.Appearance.EmojiImages != "on" {
		t.Errorf("expected default emoji_images 'on', got %q", cfg.Appearance.EmojiImages)
	}
	if cfg.Appearance.EmojiCells != 2 {
		t.Errorf("expected default emoji_cells 2, got %d", cfg.Appearance.EmojiCells)
	}

	// Default() directly should also yield these values.
	if d.Appearance.EmojiImages != "on" {
		t.Errorf("Default() emoji_images = %q, want 'on'", d.Appearance.EmojiImages)
	}
	if d.Appearance.EmojiCells != 2 {
		t.Errorf("Default() emoji_cells = %d, want 2", d.Appearance.EmojiCells)
	}
}

// MouseWheelLines: default is 3, an unset/zero value is coerced to 3 on
// Load (defends against partial [appearance] blocks), and an explicit
// positive value passes through.
func TestConfig_MouseWheelLines(t *testing.T) {
	// Default value from Default().
	if d := Default(); d.Appearance.MouseWheelLines != 3 {
		t.Errorf("Default() mouse_wheel_lines = %d, want 3", d.Appearance.MouseWheelLines)
	}

	// Missing key in [appearance]: Load should fall back to 3.
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("[appearance]\ntheme = \"nord\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Appearance.MouseWheelLines != 3 {
		t.Errorf("missing key: mouse_wheel_lines = %d, want 3", cfg.Appearance.MouseWheelLines)
	}

	// Explicit override passes through.
	path2 := filepath.Join(dir, "config2.toml")
	if err := os.WriteFile(path2, []byte("[appearance]\nmouse_wheel_lines = 7\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cfg2, err := Load(path2)
	if err != nil {
		t.Fatal(err)
	}
	if cfg2.Appearance.MouseWheelLines != 7 {
		t.Errorf("override: mouse_wheel_lines = %d, want 7", cfg2.Appearance.MouseWheelLines)
	}

	// Negative or zero explicit values are clamped to the default 3.
	path3 := filepath.Join(dir, "config3.toml")
	if err := os.WriteFile(path3, []byte("[appearance]\nmouse_wheel_lines = -2\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cfg3, err := Load(path3)
	if err != nil {
		t.Fatal(err)
	}
	if cfg3.Appearance.MouseWheelLines != 3 {
		t.Errorf("negative clamp: mouse_wheel_lines = %d, want 3", cfg3.Appearance.MouseWheelLines)
	}
}

func TestConfig_ImageOverrides(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	data := []byte(`
[appearance]
image_protocol = "halfblock"
max_image_rows = 10

[cache]
max_image_cache_mb = 50
identity_ttl_days = 0
`)
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Appearance.ImageProtocol != "halfblock" {
		t.Errorf("expected image_protocol 'halfblock', got %q", cfg.Appearance.ImageProtocol)
	}
	if cfg.Appearance.MaxImageRows != 10 {
		t.Errorf("expected max_image_rows 10, got %d", cfg.Appearance.MaxImageRows)
	}
	if cfg.Cache.MaxImageCacheMB != 50 {
		t.Errorf("expected max_image_cache_mb 50, got %d", cfg.Cache.MaxImageCacheMB)
	}
	if cfg.Cache.IdentityTTLDays != 0 {
		t.Errorf("expected identity_ttl_days 0, got %d", cfg.Cache.IdentityTTLDays)
	}
}

func TestConfig_EmojiOverrides(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	data := []byte(`
[appearance]
emoji_images = "off"
emoji_cells = 1
`)
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Appearance.EmojiImages != "off" {
		t.Errorf("expected emoji_images 'off', got %q", cfg.Appearance.EmojiImages)
	}
	if cfg.Appearance.EmojiCells != 1 {
		t.Errorf("expected emoji_cells 1, got %d", cfg.Appearance.EmojiCells)
	}
}

func TestConfig_EmojiClamp(t *testing.T) {
	// emoji_cells outside {1, 2} clamps to 2.
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("[appearance]\nemoji_cells = 5\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Appearance.EmojiCells != 2 {
		t.Errorf("emoji_cells=5 should clamp to 2, got %d", cfg.Appearance.EmojiCells)
	}

	// emoji_cells = 0 (unset after partial [appearance]) clamps to 2.
	path2 := filepath.Join(dir, "config2.toml")
	if err := os.WriteFile(path2, []byte("[appearance]\ntheme = \"nord\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cfg2, err := Load(path2)
	if err != nil {
		t.Fatal(err)
	}
	if cfg2.Appearance.EmojiCells != 2 {
		t.Errorf("unset emoji_cells should default to 2, got %d", cfg2.Appearance.EmojiCells)
	}
	if cfg2.Appearance.EmojiImages != "on" {
		t.Errorf("unset emoji_images should default to 'on', got %q", cfg2.Appearance.EmojiImages)
	}

	// emoji_images with an unrecognized value clamps to "on".
	path3 := filepath.Join(dir, "config3.toml")
	if err := os.WriteFile(path3, []byte("[appearance]\nemoji_images = \"weird\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cfg3, err := Load(path3)
	if err != nil {
		t.Fatal(err)
	}
	if cfg3.Appearance.EmojiImages != "on" {
		t.Errorf("unrecognized emoji_images should clamp to 'on', got %q", cfg3.Appearance.EmojiImages)
	}

	// emoji_cells = 1 explicit value passes through (valid).
	path4 := filepath.Join(dir, "config4.toml")
	if err := os.WriteFile(path4, []byte("[appearance]\nemoji_cells = 1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cfg4, err := Load(path4)
	if err != nil {
		t.Fatal(err)
	}
	if cfg4.Appearance.EmojiCells != 1 {
		t.Errorf("emoji_cells=1 should pass through, got %d", cfg4.Appearance.EmojiCells)
	}
}

// loadConfigString writes body to a temp config file and Loads it,
// the same shape the other config tests use.
func loadConfigString(t *testing.T, body string) Config {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// The two [marks] options default in opposite directions: an unset
// config yields persist_all off (lowercase marks temporary) and
// show_jump_overlay on.
func TestConfig_MarksDefaults(t *testing.T) {
	cfg := loadConfigString(t, "")
	if cfg.Marks.PersistAll {
		t.Error("persist_all must default to off (lowercase marks are session-only)")
	}
	if cfg.Marks.ShowJumpOverlay != nil {
		t.Fatalf("show_jump_overlay must be unset (nil) by default, got %v", *cfg.Marks.ShowJumpOverlay)
	}
	if !cfg.EffectiveShowJumpOverlay() {
		t.Error("unset show_jump_overlay must resolve to on")
	}
}

func TestConfig_MarksPersistAllExplicit(t *testing.T) {
	cfg := loadConfigString(t, "[marks]\npersist_all = true\n")
	if !cfg.Marks.PersistAll {
		t.Error("persist_all = true must be honoured")
	}
}

func TestConfig_MarksShowJumpOverlayExplicit(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want bool
	}{
		{"on", "[marks]\nshow_jump_overlay = true\n", true},
		{"off", "[marks]\nshow_jump_overlay = false\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := loadConfigString(t, tc.body)
			if cfg.Marks.ShowJumpOverlay == nil {
				t.Fatal("an explicit show_jump_overlay must set the pointer")
			}
			if got := cfg.EffectiveShowJumpOverlay(); got != tc.want {
				t.Fatalf("EffectiveShowJumpOverlay = %v, want %v", got, tc.want)
			}
		})
	}
}

// The whole point of the *bool: an explicit false must be
// distinguishable from leaving the option unset, so a user who flips
// the option off is not silently re-defaulted to on.
func TestConfig_MarksShowJumpOverlayFalseDistinguishableFromUnset(t *testing.T) {
	unset := loadConfigString(t, "")
	off := loadConfigString(t, "[marks]\nshow_jump_overlay = false\n")

	if unset.Marks.ShowJumpOverlay != nil {
		t.Fatalf("unset must leave the pointer nil, got %v", *unset.Marks.ShowJumpOverlay)
	}
	if off.Marks.ShowJumpOverlay == nil || *off.Marks.ShowJumpOverlay {
		t.Fatalf("explicit false must set the pointer to false, got %v", off.Marks.ShowJumpOverlay)
	}
	if unset.EffectiveShowJumpOverlay() == off.EffectiveShowJumpOverlay() {
		t.Fatal("unset and explicit false must resolve differently")
	}
}

// An unset [compose].stay_in_insert_after_send is off: sending drops back
// to normal mode unless the user asks otherwise.
func TestConfig_ComposeStayInInsertDefault(t *testing.T) {
	if loadConfigString(t, "").Compose.StayInInsertAfterSend {
		t.Error("unset stay_in_insert_after_send must be off")
	}
}

func TestSyncDrafts(t *testing.T) {
	cases := []struct {
		name, body string
		want       bool
	}{
		{"unset is on", "", true},
		{"on", "[compose]\nsync_drafts = true\n", true},
		{"off", "[compose]\nsync_drafts = false\n", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := loadConfigString(t, tc.body).EffectiveSyncDrafts(); got != tc.want {
				t.Errorf("EffectiveSyncDrafts = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestConfig_ComposeStayInInsertExplicit(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want bool
	}{
		{"on", "[compose]\nstay_in_insert_after_send = true\n", true},
		{"off", "[compose]\nstay_in_insert_after_send = false\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := loadConfigString(t, tc.body).Compose.StayInInsertAfterSend; got != tc.want {
				t.Fatalf("StayInInsertAfterSend = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestResolveThemeWorkspaceWins(t *testing.T) {
	c := Config{
		Appearance: Appearance{Theme: "dark"},
		Workspaces: map[string]Workspace{
			"T01": {TeamID: "T01", Theme: "dracula"},
		},
	}
	if got := c.ResolveTheme("T01"); got != "dracula" {
		t.Errorf("ResolveTheme(T01) = %q, want dracula", got)
	}
}

func TestResolveThemeWorkspaceMissing(t *testing.T) {
	c := Config{
		Appearance: Appearance{Theme: "tokyo night"},
		Workspaces: map[string]Workspace{
			"T01": {TeamID: "T01", Theme: "dracula"},
		},
	}
	if got := c.ResolveTheme("T99"); got != "tokyo night" {
		t.Errorf("ResolveTheme(T99) = %q, want tokyo night (global)", got)
	}
}

func TestResolveThemeWorkspaceEmpty(t *testing.T) {
	// Workspace exists in map but has empty Theme.
	c := Config{
		Appearance: Appearance{Theme: "tokyo night"},
		Workspaces: map[string]Workspace{
			"T01": {TeamID: "T01", Theme: ""},
		},
	}
	if got := c.ResolveTheme("T01"); got != "tokyo night" {
		t.Errorf("ResolveTheme empty ws theme = %q, want tokyo night", got)
	}
}

func TestResolveThemeNoGlobal(t *testing.T) {
	c := Config{
		Appearance: Appearance{Theme: ""},
		Workspaces: map[string]Workspace{},
	}
	if got := c.ResolveTheme("T01"); got != "nord" {
		t.Errorf("ResolveTheme no global = %q, want nord", got)
	}
}

func TestResolveThemeNilWorkspaces(t *testing.T) {
	// A config loaded from a file that has no [workspaces] section
	// will have a nil Workspaces map. ResolveTheme must not panic.
	c := Config{
		Appearance: Appearance{Theme: "nord"},
	}
	if got := c.ResolveTheme("T01"); got != "nord" {
		t.Errorf("ResolveTheme nil workspaces = %q, want nord", got)
	}
}

func TestLoadWorkspacesLegacyTeamIDKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	data := []byte(`
[workspaces.T01ABCDEF]
theme = "dracula"
`)
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	ws, ok := cfg.Workspaces["T01ABCDEF"]
	if !ok {
		t.Fatalf("expected workspace key T01ABCDEF, got %v", cfg.Workspaces)
	}
	if ws.TeamID != "T01ABCDEF" {
		t.Errorf("TeamID = %q, want T01ABCDEF (synthesized from key)", ws.TeamID)
	}
}

func TestLoadWorkspacesSlugKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	data := []byte(`
[workspaces.work]
team_id = "T01ABCDEF"
theme = "dracula"
`)
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	ws, ok := cfg.Workspaces["work"]
	if !ok {
		t.Fatalf("expected workspace key 'work', got %v", cfg.Workspaces)
	}
	if ws.TeamID != "T01ABCDEF" {
		t.Errorf("TeamID = %q, want T01ABCDEF", ws.TeamID)
	}
}

func TestLoadWorkspacesMissingTeamIDOnSlugKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	data := []byte(`
[workspaces.work]
theme = "dracula"
`)
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("expected error for non-team-ID slug key with no team_id field")
	}
}

func TestLoadMergesTeamIDStateIntoNamedWorkspace(t *testing.T) {
	// The shape #499 leaves on disk: a slug block with team_id, and a
	// second block keyed by that team id holding only state slk wrote
	// (version_ts, and theme / sidebar_width when those were saved the
	// same way). Startup should fold the state into the named block.
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	data := []byte(`
[workspaces.my-company]
team_id = "T01ABCDEF"
theme = "nord"

[workspaces.T01ABCDEF]
version_ts = "1795162663"
sidebar_width = 28
theme = "dracula"

[workspaces.other]
team_id = "T02OOOOOO"
`)
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if _, ok := cfg.Workspaces["T01ABCDEF"]; ok {
		t.Fatalf("team-id block still present: %+v", cfg.Workspaces)
	}
	ws, ok := cfg.Workspaces["my-company"]
	if !ok {
		t.Fatalf("named workspace missing: %+v", cfg.Workspaces)
	}
	if ws.TeamID != "T01ABCDEF" || ws.VersionTS != "1795162663" || ws.SidebarWidth != 28 || ws.Theme != "nord" {
		t.Fatalf("workspace = %+v, want team T01ABCDEF, version_ts 1795162663, sidebar 28, theme nord (named wins)", ws)
	}
	if other := cfg.Workspaces["other"]; other.TeamID != "T02OOOOOO" {
		t.Fatalf("other workspace = %+v", other)
	}
}

func TestLoadMergedTeamIDBlockResolvesDefaultWorkspace(t *testing.T) {
	// default_workspace may name the team-id key the fold removes.
	// It still has to resolve to that workspace.
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	data := []byte(`
[general]
default_workspace = "T01ABCDEF"

[workspaces.my-company]
team_id = "T01ABCDEF"

[workspaces.T01ABCDEF]
version_ts = "1795162663"
`)
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	got, err := cfg.TeamIDForDefaultWorkspace()
	if err != nil {
		t.Fatalf("TeamIDForDefaultWorkspace: %v", err)
	}
	if got != "T01ABCDEF" {
		t.Fatalf("default team = %q, want T01ABCDEF", got)
	}
}

func TestLoadRefusesTeamIDBlockThatHasUserConfig(t *testing.T) {
	// A team-id block with something a person configures is a real
	// conflict, not the state-only duplicate first setup writes.
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	data := []byte(`
[workspaces.my-company]
team_id = "T01ABCDEF"

[workspaces.T01ABCDEF]
version_ts = "1795162663"
order = 1
`)
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("expected error for a team-id block that sets order")
	}
}

func TestLoadWorkspacesDuplicateTeamID(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	data := []byte(`
[workspaces.work]
team_id = "T01ABCDEF"

[workspaces.also-work]
team_id = "T01ABCDEF"
`)
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("expected error for duplicate team_id across slugs")
	}
}

func TestLoadWorkspacesMixedKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	data := []byte(`
[workspaces.work]
team_id = "T01ABCDEF"
theme = "dracula"

[workspaces.T02LEGACY]
theme = "tokyo night"
`)
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Workspaces["work"].TeamID != "T01ABCDEF" {
		t.Errorf("slug-keyed TeamID = %q", cfg.Workspaces["work"].TeamID)
	}
	if cfg.Workspaces["T02LEGACY"].TeamID != "T02LEGACY" {
		t.Errorf("legacy-keyed TeamID = %q", cfg.Workspaces["T02LEGACY"].TeamID)
	}
}

func TestLoadWorkspacesSlugKeyBadTeamID(t *testing.T) {
	// A slug-keyed block whose team_id field doesn't look like a
	// real Slack team ID should fail loudly rather than silently.
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	data := []byte(`
[workspaces.work]
team_id = "not-a-real-id"
`)
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("expected error for slug-keyed block with malformed team_id")
	}
}

func TestMatchSectionWorkspaceOverride(t *testing.T) {
	c := Config{
		Sections: map[string]SectionDef{
			"GlobalEng": {Channels: []string{"eng-*"}, Order: new(1)},
		},
		Workspaces: map[string]Workspace{
			"work": {
				TeamID: "T01",
				Sections: map[string]SectionDef{
					"WorkAlerts": {Channels: []string{"alerts"}, Order: new(1)},
				},
			},
		},
	}
	// In the "work" workspace, eng-foo should NOT match GlobalEng
	// because the per-workspace sections fully replace global.
	if got := c.MatchSection("T01", "eng-foo"); got != "" {
		t.Errorf(`MatchSection("T01", "eng-foo") = %q, want "" (override hides global)`, got)
	}
	// "alerts" matches the workspace's own section.
	if got := c.MatchSection("T01", "alerts"); got != "WorkAlerts" {
		t.Errorf(`MatchSection("T01", "alerts") = %q, want "WorkAlerts"`, got)
	}
}

func TestMatchSectionWorkspaceFallsBackToGlobal(t *testing.T) {
	c := Config{
		Sections: map[string]SectionDef{
			"GlobalEng": {Channels: []string{"eng-*"}, Order: new(1)},
		},
		Workspaces: map[string]Workspace{
			"side": {TeamID: "T02"}, // no per-workspace sections
		},
	}
	if got := c.MatchSection("T02", "eng-foo"); got != "GlobalEng" {
		t.Errorf("expected fallback to global, got %q", got)
	}
}

func TestMatchSectionUnknownTeamID(t *testing.T) {
	c := Config{
		Sections: map[string]SectionDef{
			"GlobalEng": {Channels: []string{"eng-*"}, Order: new(1)},
		},
	}
	if got := c.MatchSection("Tnope", "eng-foo"); got != "GlobalEng" {
		t.Errorf("expected global match for unknown teamID, got %q", got)
	}
}

func TestMatchSectionEmptyTeamID(t *testing.T) {
	c := Config{
		Sections: map[string]SectionDef{
			"GlobalEng": {Channels: []string{"eng-*"}, Order: new(1)},
		},
	}
	if got := c.MatchSection("", "eng-foo"); got != "GlobalEng" {
		t.Errorf("expected global match for empty teamID, got %q", got)
	}
}

func TestWorkspaceByTeamID(t *testing.T) {
	c := Config{
		Workspaces: map[string]Workspace{
			"work":   {TeamID: "T01", Theme: "dracula"},
			"T02LEG": {TeamID: "T02LEG", Theme: "nord"},
		},
	}
	if ws, ok := c.WorkspaceByTeamID("T01"); !ok || ws.Theme != "dracula" {
		t.Errorf("WorkspaceByTeamID(T01) = %+v, %v", ws, ok)
	}
	if ws, ok := c.WorkspaceByTeamID("T02LEG"); !ok || ws.Theme != "nord" {
		t.Errorf("WorkspaceByTeamID(T02LEG) = %+v, %v", ws, ok)
	}
	if _, ok := c.WorkspaceByTeamID("nope"); ok {
		t.Error("expected WorkspaceByTeamID(nope) to be not found")
	}
}

func TestTeamIDForDefaultWorkspaceSlug(t *testing.T) {
	c := Config{
		General: General{DefaultWorkspace: "work"},
		Workspaces: map[string]Workspace{
			"work": {TeamID: "T01ABCDEF"},
		},
	}
	got, err := c.TeamIDForDefaultWorkspace()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "T01ABCDEF" {
		t.Errorf("got %q, want T01ABCDEF", got)
	}
}

func TestTeamIDForDefaultWorkspaceLegacyKey(t *testing.T) {
	c := Config{
		General: General{DefaultWorkspace: "T01ABCDEF"},
		Workspaces: map[string]Workspace{
			"T01ABCDEF": {TeamID: "T01ABCDEF"},
		},
	}
	got, err := c.TeamIDForDefaultWorkspace()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "T01ABCDEF" {
		t.Errorf("got %q, want T01ABCDEF", got)
	}
}

func TestTeamIDForDefaultWorkspaceEmpty(t *testing.T) {
	c := Config{} // unset
	got, err := c.TeamIDForDefaultWorkspace()
	if err != nil {
		t.Fatalf("unexpected error for unset default: %v", err)
	}
	if got != "" {
		t.Errorf("got %q, want empty string", got)
	}
}

func TestTeamIDForDefaultWorkspaceUnknownSlug(t *testing.T) {
	c := Config{
		General:    General{DefaultWorkspace: "ghost"},
		Workspaces: map[string]Workspace{"work": {TeamID: "T01"}},
	}
	if _, err := c.TeamIDForDefaultWorkspace(); err == nil {
		t.Fatal("expected error for unknown slug")
	}
}

func TestLoadWorkspaceOrder(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	contents := `
[workspaces.work]
team_id = "T01ABCDEF"
order = 1

[workspaces.side]
team_id = "T02XYZABC"
order = 2

[workspaces.oss]
team_id = "T03QQQRRR"
`
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Workspaces["work"].Order; got != 1 {
		t.Errorf("work order = %d, want 1", got)
	}
	if got := cfg.Workspaces["side"].Order; got != 2 {
		t.Errorf("side order = %d, want 2", got)
	}
	if got := cfg.Workspaces["oss"].Order; got != 0 {
		t.Errorf("oss order (unset) = %d, want 0", got)
	}
}

func TestEffectiveUseSlackSections_DefaultTrue(t *testing.T) {
	cfg := Config{}
	if !cfg.EffectiveUseSlackSections("T1") {
		t.Errorf("default should be true")
	}
}

func TestEffectiveUseSlackSections_GlobalFalse(t *testing.T) {
	f := false
	cfg := Config{General: General{UseSlackSections: &f}}
	if cfg.EffectiveUseSlackSections("T1") {
		t.Errorf("global=false should disable")
	}
}

func TestEffectiveUseSlackSections_WorkspaceOverride(t *testing.T) {
	tr, fa := true, false
	// Global=true (default), workspace=false → false
	cfg := Config{
		Workspaces: map[string]Workspace{
			"work": {TeamID: "T1", UseSlackSections: &fa},
		},
	}
	if cfg.EffectiveUseSlackSections("T1") {
		t.Errorf("workspace override (false) should win over global (true)")
	}
	// Global=false, workspace=true → true
	cfg2 := Config{
		General: General{UseSlackSections: &fa},
		Workspaces: map[string]Workspace{
			"work": {TeamID: "T1", UseSlackSections: &tr},
		},
	}
	if !cfg2.EffectiveUseSlackSections("T1") {
		t.Errorf("workspace override (true) should win over global (false)")
	}
}

func TestEffectiveUseSlackSections_UnknownTeamUsesGlobal(t *testing.T) {
	f := false
	cfg := Config{General: General{UseSlackSections: &f}}
	if cfg.EffectiveUseSlackSections("T_UNKNOWN") {
		t.Errorf("unknown team should fall through to global=false")
	}
}

func TestConfig_RightAlignBadges(t *testing.T) {
	for _, tc := range []struct {
		toml string
		want bool
	}{{"", false}, {"[sidebar]\nright_align_badges = true\n", true}} {
		cfg := loadConfigString(t, tc.toml)
		if cfg.Sidebar.RightAlignBadges != tc.want {
			t.Errorf("%q: right_align_badges = %v, want %v", tc.toml, cfg.Sidebar.RightAlignBadges, tc.want)
		}
	}
}

func TestConfig_ChannelIndent(t *testing.T) {
	cfg := loadConfigString(t, "[sidebar]\nchannel_indent = 3\n")
	if cfg.Sidebar.ChannelIndent != 3 {
		t.Errorf("channel_indent = %d, want 3", cfg.Sidebar.ChannelIndent)
	}
}

func TestConfig_SidebarSlackOptions(t *testing.T) {
	cfg := loadConfigString(t, "[sidebar]\nslack_style = true\nprivate_glyph = \"L\"\nactive_only = true\nmouse_resize = true\n")
	s := cfg.Sidebar
	if !s.SlackStyle || s.PrivateGlyph != "L" || !s.ActiveOnly || !s.MouseResize {
		t.Errorf("parsed %+v", s)
	}
}

func TestMatchSectionAndOrder_ExplicitOrder(t *testing.T) {
	c := Config{
		Sections: map[string]SectionDef{
			"Eng": {Channels: []string{"eng-general:1", "eng-alerts:2"}, Order: new(1)},
		},
	}
	if section, order := c.MatchSectionAndOrder("", "eng-general"); section != "Eng" || order != 1 {
		t.Errorf(`MatchSectionAndOrder("eng-general") = (%q, %d), want ("Eng", 1)`, section, order)
	}
	if section, order := c.MatchSectionAndOrder("", "eng-alerts"); section != "Eng" || order != 2 {
		t.Errorf(`MatchSectionAndOrder("eng-alerts") = (%q, %d), want ("Eng", 2)`, section, order)
	}
}

func TestMatchSectionAndOrder_NoOrderDefaultsZero(t *testing.T) {
	c := Config{
		Sections: map[string]SectionDef{
			"Eng": {Channels: []string{"eng-general"}, Order: new(1)},
		},
	}
	if section, order := c.MatchSectionAndOrder("", "eng-general"); section != "Eng" || order != 0 {
		t.Errorf(`MatchSectionAndOrder = (%q, %d), want ("Eng", 0)`, section, order)
	}
}

func TestMatchSectionAndOrder_GlobPattern(t *testing.T) {
	c := Config{
		Sections: map[string]SectionDef{
			"Team": {Channels: []string{"team-*:5"}, Order: new(1)},
		},
	}
	if section, order := c.MatchSectionAndOrder("", "team-alpha"); section != "Team" || order != 5 {
		t.Errorf(`MatchSectionAndOrder("team-alpha") = (%q, %d), want ("Team", 5)`, section, order)
	}
}

func TestMatchSectionAndOrder_NonNumericSuffixTreatedAsLiteral(t *testing.T) {
	// "weird:abc" — suffix after colon is not an integer. Whole thing
	// is the pattern; order defaults to 0. Slack channel names can't
	// contain colons, so this match will only succeed if a user
	// literally configures such a pattern; we don't error on it.
	c := Config{
		Sections: map[string]SectionDef{
			"Misc": {Channels: []string{"weird:abc"}, Order: new(1)},
		},
	}
	// The literal pattern matches the literal string "weird:abc".
	if section, order := c.MatchSectionAndOrder("", "weird:abc"); section != "Misc" || order != 0 {
		t.Errorf(`MatchSectionAndOrder("weird:abc") = (%q, %d), want ("Misc", 0)`, section, order)
	}
	// And "weird" alone does NOT match (we did not split off the :abc).
	if section, _ := c.MatchSectionAndOrder("", "weird"); section != "" {
		t.Errorf(`MatchSectionAndOrder("weird") = %q, want "" (no split for non-numeric suffix)`, section)
	}
}

func TestMatchSectionAndOrder_NoMatchReturnsEmpty(t *testing.T) {
	c := Config{
		Sections: map[string]SectionDef{
			"Eng": {Channels: []string{"eng-*:1"}, Order: new(1)},
		},
	}
	if section, order := c.MatchSectionAndOrder("", "random"); section != "" || order != 0 {
		t.Errorf(`MatchSectionAndOrder("random") = (%q, %d), want ("", 0)`, section, order)
	}
}

func TestMatchSection_BackwardCompatWithOrderSuffix(t *testing.T) {
	// Existing MatchSection must keep working when patterns use the
	// new ":N" suffix syntax — it just discards the order.
	c := Config{
		Sections: map[string]SectionDef{
			"Eng": {Channels: []string{"eng-general:3"}, Order: new(1)},
		},
	}
	if got := c.MatchSection("", "eng-general"); got != "Eng" {
		t.Errorf(`MatchSection("eng-general") = %q, want "Eng"`, got)
	}
}

func TestMatchSectionAndOrder_WorkspaceOverride(t *testing.T) {
	c := Config{
		Sections: map[string]SectionDef{
			"GlobalEng": {Channels: []string{"eng-*:1"}, Order: new(1)},
		},
		Workspaces: map[string]Workspace{
			"work": {
				TeamID: "T01",
				Sections: map[string]SectionDef{
					"WorkAlerts": {Channels: []string{"alerts:7"}, Order: new(1)},
				},
			},
		},
	}
	if section, order := c.MatchSectionAndOrder("T01", "alerts"); section != "WorkAlerts" || order != 7 {
		t.Errorf(`MatchSectionAndOrder("T01","alerts") = (%q, %d), want ("WorkAlerts", 7)`, section, order)
	}
	// Global is shadowed for T01.
	if section, _ := c.MatchSectionAndOrder("T01", "eng-foo"); section != "" {
		t.Errorf(`MatchSectionAndOrder("T01","eng-foo") = %q, want "" (workspace shadows global)`, section)
	}
}

func TestConfig_MentionPills(t *testing.T) {
	for _, tc := range []struct {
		toml string
		want bool
	}{{"", false}, {"[sidebar]\nmention_pills = true\n", true}} {
		cfg := loadConfigString(t, tc.toml)
		if cfg.Sidebar.MentionPills != tc.want {
			t.Errorf("%q: mention_pills = %v, want %v", tc.toml, cfg.Sidebar.MentionPills, tc.want)
		}
	}
}

func TestWorkspaceVersionTSRoundTrips(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	contents := `
[workspaces.acme]
team_id = "T04T4TH8W"
version_ts = "1785403654"
`
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	ws, ok := cfg.Workspaces["acme"]
	if !ok {
		t.Fatal("workspace acme not loaded")
	}
	if ws.VersionTS != "1785403654" {
		t.Errorf("VersionTS = %q; want 1785403654", ws.VersionTS)
	}
}

func TestWorkspaceVersionTSOptional(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	contents := `
[workspaces.acme]
team_id = "T04T4TH8W"
`
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.Workspaces["acme"].VersionTS; got != "" {
		t.Errorf("VersionTS = %q; want empty when unset", got)
	}
}

func TestKittyPlacement_DefaultsAndClamp(t *testing.T) {
	if got := Default().Appearance.KittyPlacement; got != "auto" {
		t.Errorf("Default() kitty_placement = %q, want auto", got)
	}
	for body, want := range map[string]string{
		"": "auto",
		"[appearance]\nkitty_placement = \"emulated\"":   "emulated",
		"[appearance]\nkitty_placement = \"native\"":     "native",
		"[appearance]\nkitty_placement = \"sideways\"":   "auto",
		"[appearance]\nkitty_placement = \" Emulated \"": "emulated",
	} {
		if got := loadConfigString(t, body).Appearance.KittyPlacement; got != want {
			t.Errorf("config %q: kitty_placement = %q, want %q", body, got, want)
		}
	}
}

func TestConfig_ReplyAvatars(t *testing.T) {
	for _, tc := range []struct {
		toml string
		want bool
	}{{"", false}, {"[appearance]\nreply_avatars = true\n", true}} {
		cfg := loadConfigString(t, tc.toml)
		if cfg.Appearance.ReplyAvatars != tc.want {
			t.Errorf("%q: reply_avatars = %v, want %v", tc.toml, cfg.Appearance.ReplyAvatars, tc.want)
		}
	}
}

func TestConfig_ShowAvatars(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte(""), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Appearance.ShowAvatars {
		t.Error("expected show_avatars on by default")
	}

	if err := os.WriteFile(path, []byte("[appearance]\nshow_avatars = false\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Appearance.ShowAvatars {
		t.Error("expected show_avatars = false to turn avatars off")
	}
}

func TestConfig_ThreadAvatars(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte(""), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Appearance.ThreadAvatars {
		t.Error("expected thread_avatars on by default")
	}

	if err := os.WriteFile(path, []byte("[appearance]\nthread_avatars = false\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Appearance.ThreadAvatars {
		t.Error("expected thread_avatars = false to turn thread avatars off")
	}
}

func TestConfig_ShowWorkspaceRail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	for body, want := range map[string]bool{"": true, "[appearance]\nshow_workspace_rail = false\n": false} {
		if err := os.WriteFile(path, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Appearance.ShowWorkspaceRail != want {
			t.Errorf("config %q: show_workspace_rail = %v, want %v", body, cfg.Appearance.ShowWorkspaceRail, want)
		}
	}
}

// hide_deactivated_users is a plain bool that defaults to on: Load decodes
// over Default(), so an explicit false must still read back.
func TestConfig_HideDeactivatedUsers(t *testing.T) {
	if !loadConfigString(t, "").General.HideDeactivatedUsers {
		t.Error("hide_deactivated_users must default to on")
	}
	if loadConfigString(t, "[general]\nhide_deactivated_users = false\n").General.HideDeactivatedUsers {
		t.Error("explicit hide_deactivated_users = false must be honoured")
	}
	if !loadConfigString(t, "[general]\nhide_deactivated_users = true\n").General.HideDeactivatedUsers {
		t.Error("explicit hide_deactivated_users = true must be honoured")
	}
}

// A [general] block without the key, the common case (default_workspace is
// set there), keeps the option on.
func TestHideDeactivatedUsersPartialGeneralBlockKeepsDefault(t *testing.T) {
	cfg := loadConfigString(t, "[general]\ndefault_workspace = \"work\"\n")
	if !cfg.General.HideDeactivatedUsers {
		t.Fatal("a [general] block without hide_deactivated_users turned the option off")
	}
}

func TestSidebarSortDMsByRecency(t *testing.T) {
	if !Default().Sidebar.SortDMsByRecency {
		t.Error("default should be on")
	}
	cfg := loadConfigString(t, "[sidebar]\nsort_dms_by_recency = false\n")
	if cfg.Sidebar.SortDMsByRecency {
		t.Error("sort_dms_by_recency = false did not load")
	}
}

func TestSidebarSortChannels(t *testing.T) {
	if got := Default().Sidebar.SortChannels; got != "auto" {
		t.Errorf("default = %q, want auto", got)
	}
	for body, want := range map[string]string{
		"": "auto",
		"[sidebar]\nsort_channels = \"recent\"\n":         "recent",
		"[sidebar]\nsort_channels = \" Alphabetical \"\n": "alphabetical",
		"[sidebar]\nsort_channels = \"newest\"\n":         "auto",
	} {
		if got := loadConfigString(t, body).Sidebar.SortChannels; got != want {
			t.Errorf("%q: SortChannels = %q, want %q", body, got, want)
		}
	}
}

func TestSidebarStartCollapsed(t *testing.T) {
	if Default().Sidebar.StartCollapsed {
		t.Error("default should be off")
	}
	cfg := loadConfigString(t, "[sidebar]\nstart_collapsed = true\n")
	if !cfg.Sidebar.StartCollapsed {
		t.Error("start_collapsed = true did not load")
	}
}

func TestSectionsCollapsedAndBuiltinOrder(t *testing.T) {
	cfg := loadConfigString(t, `
[sections."Channels"]
order = -1
collapsed = false

[sections."Alerts"]
channels = ["alerts-*"]
order = 2
collapsed = true

[sections."Direct Messages"]
order = 1

[workspaces.work]
team_id = "T01ABCDEF"

[workspaces.work.sections."Apps"]
collapsed = false
`)

	global := cfg.SectionsFor("T09OTHER")
	if c := global["Channels"].Collapsed; c == nil || *c {
		t.Errorf("Channels collapsed = %v, want false", c)
	}
	if c := global["Alerts"].Collapsed; c == nil || !*c {
		t.Errorf("Alerts collapsed = %v, want true", c)
	}
	if c := global["Direct Messages"].Collapsed; c != nil {
		t.Errorf("Direct Messages collapsed = %v, want unset", *c)
	}
	if got := cfg.SectionOrder("T09OTHER", "Channels"); got != -1 {
		t.Errorf("Channels order = %d, want -1", got)
	}

	if name, _ := cfg.MatchSectionAndOrder("T09OTHER", "general"); name != "" {
		t.Errorf("a built-in entry without channels matched general into %q", name)
	}

	ws := cfg.SectionsFor("T01ABCDEF")
	if _, ok := ws["Channels"]; ok || len(ws) != 1 {
		t.Errorf("workspace sections = %v, want only Apps", ws)
	}
	if o := ws["Apps"].Order; o != nil {
		t.Errorf("Apps order = %d, want unset", *o)
	}
	if got := cfg.SectionOrder("T01ABCDEF", "Apps"); got != 0 {
		t.Errorf("SectionOrder of an entry without order = %d, want 0", got)
	}
}

func TestSidebarCatchUp(t *testing.T) {
	if Default().Sidebar.CatchUp {
		t.Error("default should be off")
	}
	if cfg := loadConfigString(t, "[sidebar]\ncatch_up = true\n"); !cfg.Sidebar.CatchUp {
		t.Error("catch_up = true did not load")
	}
}

func TestSidebarShowUnreadInCollapsed(t *testing.T) {
	if Default().Sidebar.ShowUnreadInCollapsed {
		t.Error("default should be off")
	}
	cfg := loadConfigString(t, "[sidebar]\nshow_unread_in_collapsed = true\n")
	if !cfg.Sidebar.ShowUnreadInCollapsed {
		t.Error("show_unread_in_collapsed = true did not load")
	}
}

func TestConfig_TransparentBackground(t *testing.T) {
	if Default().Appearance.TransparentBackground {
		t.Error("Default() transparent_background = true, want false")
	}
	if loadConfigString(t, "[appearance]\ntheme = \"dark\"\n").Appearance.TransparentBackground {
		t.Error("unset transparent_background read back true, want false")
	}
	if !loadConfigString(t, "[appearance]\ntransparent_background = true\n").Appearance.TransparentBackground {
		t.Error("transparent_background = true read back false")
	}
}

// click_opens_thread (#197) defaults to on and an explicit false reads
// back, since Load decodes over Default().
func TestConfig_ClickOpensThread(t *testing.T) {
	if !loadConfigString(t, "").Appearance.ClickOpensThread {
		t.Error("click_opens_thread must default to on")
	}
	if loadConfigString(t, "[appearance]\nclick_opens_thread = false\n").Appearance.ClickOpensThread {
		t.Error("click_opens_thread = false must read back as off")
	}
}

func TestImageLoading(t *testing.T) {
	for body, want := range map[string]string{
		"":                                     "trusted",
		"[general]\ndownload_dir = \"/\"\n":    "trusted",
		"[general]\nimage_loading = \"off\"\n": "off",
		"[general]\nimage_loading = \"Confirm\"\n": "confirm",
		// A typo takes the strict side rather than loading images.
		"[general]\nimage_loading = \"of\"\n": "confirm",
	} {
		if got := loadConfigString(t, body).General.ImageLoading; got != want {
			t.Errorf("%q: image_loading = %q, want %q", body, got, want)
		}
	}
	cfg := loadConfigString(t, "[general]\ntrusted_image_hosts = [\"githubassets.com\"]\n")
	if got := cfg.General.TrustedImageHosts; len(got) != 1 || got[0] != "githubassets.com" {
		t.Errorf("trusted_image_hosts = %v", got)
	}
}

func TestResolveDefaultChannel(t *testing.T) {
	c := Config{Workspaces: map[string]Workspace{
		"acme": {TeamID: "T01", DefaultChannel: " #42_all "},
		"beta": {TeamID: "T02"},
	}}
	if got := c.ResolveDefaultChannel("T01"); got != "#42_all" {
		t.Errorf("ResolveDefaultChannel(T01) = %q, want #42_all", got)
	}
	if got := c.ResolveDefaultChannel("T02"); got != "" {
		t.Errorf("ResolveDefaultChannel(T02) = %q, want empty", got)
	}
	if got := c.ResolveDefaultChannel("TMISSING"); got != "" {
		t.Errorf("ResolveDefaultChannel(TMISSING) = %q, want empty", got)
	}
}

// default_channel reads back from a config file, per workspace.
func TestConfig_DefaultChannel(t *testing.T) {
	cfg := loadConfigString(t, "[workspaces.acme]\nteam_id = \"T01ABCDEF\"\ndefault_channel = \"#general\"\n")
	if got := cfg.ResolveDefaultChannel("T01ABCDEF"); got != "#general" {
		t.Errorf("default_channel = %q, want #general", got)
	}
}

func TestLoad_NotificationsThreadAndActiveChannel(t *testing.T) {
	cfg := loadConfigString(t, "[notifications]\non_thread_reply = true\non_active_channel = true\n")

	if !cfg.Notifications.OnThreadReply {
		t.Error("on_thread_reply = true should load")
	}
	if !cfg.Notifications.OnActiveChannel {
		t.Error("on_active_channel = true should load")
	}
	if !cfg.Notifications.OnMention || !cfg.Notifications.OnDM {
		t.Error("setting the new keys should not reset the other defaults")
	}
}

// [compose] vim_mode is opt-in: unset is off, and an explicit value is
// read as given.
func TestConfig_ComposeVimMode(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want bool
	}{
		{"unset", "", false},
		{"on", "[compose]\nvim_mode = true\n", true},
		{"off", "[compose]\nvim_mode = false\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := loadConfigString(t, tc.body).Compose.VimMode; got != tc.want {
				t.Fatalf("VimMode = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSpellcheckSettings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, tc := range []struct {
		name, body string
		on         bool
		languages  []string
		underline  string
	}{
		{"unset", "", false, []string{"en_US"}, "curly"},
		{"on", "[compose]\nspellcheck = true\n", true, []string{"en_US"}, "curly"},
		{"no languages", "[compose]\nspellcheck_languages = []\n", false, []string{"en_US"}, "curly"},
		{"plain", "[compose]\nspellcheck_underline = \" Plain \"\n", false, []string{"en_US"}, "plain"},
		{"unknown underline", "[compose]\nspellcheck_underline = \"wavy\"\n", false, []string{"en_US"}, "curly"},
		{"home path", "[compose]\nspellcheck_languages = [\"~/d/de_DE\"]\n", false, []string{filepath.Join(home, "d/de_DE")}, "curly"},
		{"two languages", "[compose]\nspellcheck_languages = [\"en_US\", \"de_DE\"]\n", false, []string{"en_US", "de_DE"}, "curly"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := loadConfigString(t, tc.body).Compose
			if got.Spellcheck != tc.on {
				t.Errorf("Spellcheck = %v, want %v", got.Spellcheck, tc.on)
			}
			if !slices.Equal(got.SpellcheckLanguages, tc.languages) {
				t.Errorf("SpellcheckLanguages = %q, want %q", got.SpellcheckLanguages, tc.languages)
			}
			if got.SpellcheckUnderline != tc.underline {
				t.Errorf("SpellcheckUnderline = %q, want %q", got.SpellcheckUnderline, tc.underline)
			}
		})
	}

	t.Run("no config file", func(t *testing.T) {
		cfg, err := Load(filepath.Join(home, "none.toml"))
		if err != nil {
			t.Fatal(err)
		}
		if got := cfg.Compose.SpellcheckLanguages; !slices.Equal(got, []string{"en_US"}) {
			t.Errorf("SpellcheckLanguages = %q, want en_US", got)
		}
	})
}
