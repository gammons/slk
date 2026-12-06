package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gammons/slk/internal/config"
)

// TestUISettingsFromConfig_ComposeVimMode reads [compose] vim_mode the way
// run() does: unset means off.
func TestUISettingsFromConfig_ComposeVimMode(t *testing.T) {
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
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, err := config.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := uiSettingsFromConfig(cfg).ComposeVimMode; got != tc.want {
				t.Errorf("ComposeVimMode = %v, want %v", got, tc.want)
			}
		})
	}
}
