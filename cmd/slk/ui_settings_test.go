package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/config"
	"github.com/gammons/slk/internal/ui"
	"github.com/gammons/slk/internal/ui/sidebar"
)

func TestDynamicTitleFromConfig(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		wantName   bool
	}{
		{name: "unset"},
		{name: "off", body: "[appearance]\ndynamic_title = false\n"},
		{name: "on", body: "[appearance]\ndynamic_title = true\n", wantName: true},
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
			a := ui.NewApp()
			applyUISettings(a, uiSettingsFromConfig(cfg))
			a.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
			a.Update(ui.WorkspaceSwitchedMsg{TeamID: "T1", Channels: []sidebar.ChannelItem{{ID: "C1", Name: "general", Type: "channel"}}})
			a.Update(ui.ChannelSelectedMsg{ID: "C1", Name: "general", Type: "channel"})
			if got := a.View().WindowTitle; strings.HasPrefix(got, "#general · ") != tc.wantName {
				t.Errorf("window title = %q; want conversation name: %t", got, tc.wantName)
			}
		})
	}
}
