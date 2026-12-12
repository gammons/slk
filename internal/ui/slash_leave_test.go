package ui

import (
	"errors"
	"strings"
	"testing"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/ui/sidebar"
)

type leaveCall struct{ teamID, channelID string }

// leaveApp is a slashApp on C1 (#general) with #random in the sidebar,
// whose leaves are recorded and answered with err.
func leaveApp(t *testing.T, err error) (*App, *[]leaveCall) {
	t.Helper()
	a, _ := slashApp(t, nil)
	calls := &[]leaveCall{}
	a.SetChannelService(core.NewChannelService(core.ChannelServiceFuncs{
		Lookup: func(id ids.ChannelID) (string, string, bool) {
			return map[ids.ChannelID]string{"C1": "general", "C2": "random"}[id], "channel", true
		},
		Leave: func(team ids.TeamID, ch ids.ChannelID) error {
			*calls = append(*calls, leaveCall{string(team), string(ch)})
			return err
		},
	}))
	a.SetChannels([]sidebar.ChannelItem{
		{ID: "C1", Name: "general", Type: "channel"},
		{ID: "C2", Name: "random", Type: "channel"},
	})
	a.activeChannelID = "C1"
	return a, calls
}

// /leave leaves the conversation on screen and opens another one.
func TestSlashLeave_LeavesTheConversationOnScreen(t *testing.T) {
	a, calls := leaveApp(t, nil)
	a.compose.SetValue("/leave")
	done := deliveredMsgs[leaveDoneMsg](t, pressEnter(a))
	if len(*calls) != 1 || (*calls)[0] != (leaveCall{"T1", "C1"}) {
		t.Fatalf("Leave calls = %+v, want [{T1 C1}]", *calls)
	}
	_, cmd := a.Update(done[0])
	if !strings.Contains(statusbarText(a), "Left #general") {
		t.Errorf("status bar = %q, want the toast", statusbarText(a))
	}
	sel := deliveredMsgs[ChannelSelectedMsg](t, cmd)
	if len(sel) != 1 || sel[0].ID != "C2" {
		t.Errorf("opened %+v, want C2", sel)
	}
}

// /leave space leaves the workspace on screen, naming no conversation.
func TestSlashLeave_Space(t *testing.T) {
	for _, typed := range []string{"/leave space", "/part workspace"} {
		a, calls := leaveApp(t, nil)
		a.compose.SetValue(typed)
		done := deliveredMsgs[leaveDoneMsg](t, pressEnter(a))
		if len(*calls) != 1 || (*calls)[0] != (leaveCall{"T1", ""}) {
			t.Fatalf("%s: Leave calls = %+v, want [{T1 }]", typed, *calls)
		}
		a.Update(done[0])
		if !strings.Contains(statusbarText(a), "Left this space") {
			t.Errorf("%s: status bar = %q", typed, statusbarText(a))
		}
	}
}

// Anything else after /leave is refused with the usage, leaving nothing.
func TestSlashLeave_Usage(t *testing.T) {
	a, calls := leaveApp(t, nil)
	a.compose.SetValue("/close #random")
	_ = pressEnter(a)
	if len(*calls) != 0 {
		t.Errorf("Leave called: %+v", *calls)
	}
	if !strings.Contains(statusbarText(a), "Usage: /close [space]") {
		t.Errorf("status bar = %q", statusbarText(a))
	}
	if got := a.compose.Value(); got != "/close #random" {
		t.Errorf("compose = %q, want the text back", got)
	}
}

// A refused leave says why, gives the text back and stays put.
func TestSlashLeave_Error(t *testing.T) {
	a, _ := leaveApp(t, errors.New("boom"))
	a.compose.SetValue("/leave")
	before := a.sidebar.SelectedID()
	done := deliveredMsgs[leaveDoneMsg](t, pressEnter(a))
	a.Update(done[0])
	if got := a.sidebar.SelectedID(); got != before {
		t.Errorf("a failed leave moved the sidebar from %q to %q", before, got)
	}
	if !strings.Contains(statusbarText(a), "Could not leave #general: boom") {
		t.Errorf("status bar = %q", statusbarText(a))
	}
	if got := a.compose.Value(); got != "/leave" {
		t.Errorf("compose = %q, want the text back", got)
	}
}
