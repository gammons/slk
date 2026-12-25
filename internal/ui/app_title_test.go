package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/sidebar"
)

func TestFormatTitle(t *testing.T) {
	tests := []struct {
		name     string
		initials string
		active   int
		other    int
		want     string
	}{
		{"no unreads", "SW", 0, 0, "slk SW"},
		{"active only", "SW", 3, 0, "slk SW (3)"},
		{"other only", "SW", 0, 1, "slk SW +1"},
		{"both", "SW", 3, 1, "slk SW (3) +1"},
		{"max values", "SW", 99, 99, "slk SW (99) +99"},
		{"fallback initials", "?", 0, 0, "slk ?"},
		{"fallback initials with unreads", "?", 5, 2, "slk ? (5) +2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := formatTitle(tt.initials, tt.active, tt.other)
			if got != tt.want {
				t.Errorf("formatTitle(%q, %d, %d) = %q want %q",
					tt.initials, tt.active, tt.other, got, tt.want)
			}
		})
	}
}

// TestComputeWindowTitle covers the full pipeline from raw inputs to
// rendered title. The pre-bootstrap branch (empty activeTeamID) MUST
// produce a stable "slk" regardless of stray non-zero counts -- a
// brief window during startup where the readers may already return
// data but the active workspace isn't yet selected.
func TestComputeWindowTitle(t *testing.T) {
	tests := []struct {
		name          string
		activeTeamID  string
		workspaceName string
		activeUnreads int
		otherUnreads  int
		want          string
	}{
		{"pre-bootstrap (no active workspace)", "", "", 0, 0, "slk"},
		{"pre-bootstrap ignores stray inputs", "", "Ignored", 99, 99, "slk"},
		{"active workspace, no unreads", "T1", "SWAP", 0, 0, "slk SW"},
		{"active workspace, with unreads", "T1", "SWAP", 3, 0, "slk SW (3)"},
		{"active + other workspaces have unreads", "T1", "SWAP", 3, 2, "slk SW (3) +2"},
		{"only other workspaces have unreads", "T1", "SWAP", 0, 1, "slk SW +1"},
		{"empty workspace name yields fallback initials", "T1", "", 0, 0, "slk ?"},
		{"single-word name uses first 2 chars", "T1", "Home", 1, 0, "slk HO (1)"},
		{"multi-word name uses initials of first two words", "T1", "StratusGrid Eng", 5, 1, "slk SE (5) +1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := computeWindowTitle(tt.activeTeamID, tt.workspaceName, tt.activeUnreads, tt.otherUnreads)
			if got != tt.want {
				t.Errorf("computeWindowTitle(%q, %q, %d, %d) = %q want %q",
					tt.activeTeamID, tt.workspaceName, tt.activeUnreads, tt.otherUnreads, got, tt.want)
			}
		})
	}
}

func TestDynamicTitleFollowsVisibleConversation(t *testing.T) {
	a := chatStatusApp(t, sidebar.ChannelItem{ID: "C1", Name: "engineering", Type: "channel"})
	a.SetChannels([]sidebar.ChannelItem{
		{ID: "C1", Name: "engineering", Type: "channel"},
		{ID: "C2", Name: "deploys", Type: "private"},
		{ID: "D1", Name: "Priya Shah", Type: "dm"},
	})
	check := func(want string) {
		t.Helper()
		// Hold the unread snapshot fixed while navigation changes.
		a.windowTitle = "slk AC (3) +1"
		if got := a.View().WindowTitle; got != want {
			t.Errorf("title = %q, want %q", got, want)
		}
	}

	check("slk AC (3) +1")
	a.SetDynamicTitle(true)
	check("#engineering · AC (3) +1")
	a.Update(tea.BlurMsg{})
	check("#engineering · AC (3) +1")

	a.Update(keyMod('w', tea.ModCtrl))
	a.Update(keyPress('s'))
	a.Update(ChannelSelectedMsg{ID: "D1", Name: "Priya Shah", Type: "dm"})
	check("@Priya Shah · AC (3) +1")
	a.Update(keyMod('w', tea.ModCtrl))
	a.Update(keyPress('w'))
	check("#engineering · AC (3) +1")

	a.openThreadPanel(messages.MessageItem{TS: "1.000000", Text: "Private message text"}, "C2", "1.000000")
	check("↳ #deploys · AC (3) +1")
	a.CloseThread()
	check("#engineering · AC (3) +1")
	a.Update(ActivityViewActivatedMsg{})
	check("slk AC (3) +1")
}

func TestDynamicTitleKeepsConversationNamePlainAndShort(t *testing.T) {
	name := "\x1b[31mPriya\x1b[0m\x07Shah\u202e\n" + strings.Repeat("界", 40)
	a := chatStatusApp(t, sidebar.ChannelItem{ID: "D1", Name: name, Type: "dm"})
	a.SetDynamicTitle(true)
	a.windowTitle = "slk AC"
	want := "@Priya Shah " + strings.Repeat("界", 17) + "… · AC"
	if got := a.View().WindowTitle; got != want {
		t.Errorf("title = %q, want %q", got, want)
	}
}

func TestDynamicTitleRefreshesDMNameWithoutReselect(t *testing.T) {
	a := chatStatusApp(t, sidebar.ChannelItem{ID: "D1", Name: "U123", Type: "dm"})
	a.SetDynamicTitle(true)
	a.windowTitle = "slk AC"
	check := func(want string) {
		t.Helper()
		if got := a.View().WindowTitle; got != want {
			t.Errorf("title = %q, want %q", got, want)
		}
	}

	check("@U123 · AC")
	a.Update(DMNameResolvedMsg{ChannelID: "D1", DisplayName: "Priya Shah"})
	check("@Priya Shah · AC")

	a.openThreadPanel(messages.MessageItem{TS: "1.000000", Text: "hi"}, "D1", "1.000000")
	check("↳ @Priya Shah · AC")
	a.Update(DMNameResolvedMsg{ChannelID: "D1", DisplayName: "Priya S."})
	check("↳ @Priya S. · AC")

	a.threadPanel.SetThread(messages.MessageItem{TS: "2.000000", Text: "empty"}, nil, "", "")
	check("slk AC")
	a.CloseThread()

	a.Update(DMNameResolvedMsg{ChannelID: "D1", DisplayName: "\x1b[31mPriya\x1b[0m\x07Shah\u202e"})
	check("@Priya Shah · AC")

	a.Update(ChannelSelectedMsg{ID: "D2", Name: "Saved Name", Type: "dm"})
	check("@Saved Name · AC")

	a.openThreadPanel(messages.MessageItem{TS: "3.000000", Text: "hi"}, "D1", "3.000000")
	a.Update(DMNameResolvedMsg{ChannelID: "D1", DisplayName: "Priya S."})
	check("↳ @Priya S. · AC")
}
