package ui

import (
	"strings"
	"testing"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ui/sidebar"
)

// [sidebar] sort_channels = "auto" follows the workspace's Slack pref,
// and "recent" or "alphabetical" override it.
func TestApplyChannelSort(t *testing.T) {
	for _, tc := range []struct {
		config, slack string
		want          string
	}{
		{"auto", "recent", "bravo,alpha"},
		{"auto", "", "alpha,bravo"},
		{"auto", "alphabetical", "alpha,bravo"},
		{"recent", "", "bravo,alpha"},
		{"alphabetical", "recent", "alpha,bravo"},
	} {
		a := newTestApp(t)
		a.sidebar.SetReadStateReader(func() map[string]core.ReadState {
			return map[string]core.ReadState{
				"C1": {LastReadTS: "100.000000"},
				"C2": {LastReadTS: "200.000000"},
			}
		})
		a.SetChannels([]sidebar.ChannelItem{
			{ID: "C1", Name: "alpha", Type: "channel"},
			{ID: "C2", Name: "bravo", Type: "channel"},
		})
		a.SetSidebarStyle(SidebarStyle{SortChannels: tc.config})
		a.setSlackChannelSort(tc.slack, false)

		var got []string
		for _, item := range a.sidebar.VisibleItems() {
			got = append(got, item.Name)
		}
		if strings.Join(got, ",") != tc.want {
			t.Errorf("sort_channels=%q, Slack channel_sort=%q: order = %v, want %s",
				tc.config, tc.slack, got, tc.want)
		}
	}
}
