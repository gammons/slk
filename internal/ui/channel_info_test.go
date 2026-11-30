package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/ui/sidebar"
)

func sidebarInfoApp(t *testing.T, selected string, err error) *App {
	t.Helper()
	return sidebarInfoAppWith(t, selected, core.ChannelInfo{Topic: "ship &amp; tell", Purpose: "all hands", Members: 12,
		Created: time.Date(2024, 1, 2, 12, 0, 0, 0, time.Local)}, err)
}

// sidebarInfoAppWith is sidebarInfoApp whose Info answers info.
func sidebarInfoAppWith(t *testing.T, selected string, info core.ChannelInfo, err error) *App {
	t.Helper()
	a := newTestApp(t, withSize(160, 40), withActiveTeam("T1"), withChannels(
		sidebar.ChannelItem{ID: "C1", Name: "general", Type: "channel"},
		sidebar.ChannelItem{ID: "G1", Name: "priya, sam", Type: "group_dm"},
		sidebar.ChannelItem{ID: "D1", Name: "priya", Type: "dm", DMUserID: "U7"},
	))
	setChannelFuncsForTest(a, core.ChannelServiceFuncs{
		Info: func(_ context.Context, team ids.TeamID, ch ids.ChannelID) (core.ChannelInfo, error) {
			if team != "T1" || string(ch) != selected {
				t.Errorf("Info(%q, %q), want (T1, %s)", team, ch, selected)
			}
			return info, err
		},
	})
	a.focusedPanel = PanelSidebar
	a.sidebar.SelectByID(selected)
	if got := a.sidebar.SelectedID(); got != selected {
		t.Fatalf("precondition: selected %q, want %q", got, selected)
	}
	return a
}

func promptText(a *App) string { return ansi.Strip(a.confirmPrompt.View()) }

func TestSidebarK_DMOpensProfile(t *testing.T) {
	a := sidebarInfoApp(t, "D1", nil)
	_, cmd := a.Update(keyPress('K'))
	team, user := a.userProfile.Target()
	if a.mode != ModeUserProfile || team != "T1" || user != "U7" || cmd == nil {
		t.Fatalf("mode=%v target=(%q,%q) cmd nil=%v", a.mode, team, user, cmd == nil)
	}
}

func TestSidebarK_ChannelShowsInfo(t *testing.T) {
	for id, kind := range map[string]string{"C1": "Channel", "G1": "Group DM"} {
		a := sidebarInfoApp(t, id, nil)
		_, cmd := a.Update(keyPress('K'))
		if a.mode != ModeConfirm || !strings.Contains(promptText(a), "Loading") {
			t.Fatalf("%s: mode=%v, prompt:\n%s", id, a.mode, promptText(a))
		}
		a.Update(deliveredMsgs[ChannelInfoLoadedMsg](t, cmd)[0])
		for _, want := range []string{kind, "12 members · created Jan 2, 2024", "Topic: ship & tell"} {
			if !strings.Contains(promptText(a), want) {
				t.Errorf("%s: prompt lacks %q:\n%s", id, want, promptText(a))
			}
		}
		// A group DM's purpose is Slack's generated "Group messaging with: @handles".
		if hasPurpose := strings.Contains(promptText(a), "Purpose:"); hasPurpose != (id == "C1") {
			t.Errorf("%s: Purpose shown=%v:\n%s", id, hasPurpose, promptText(a))
		}
		a.Update(keyPress('K'))
		if a.mode != ModeNormal || a.focusedPanel != PanelSidebar {
			t.Errorf("%s: after close mode=%v panel=%v", id, a.mode, a.focusedPanel)
		}
	}
}

func TestSidebarK_ChannelInfoError(t *testing.T) {
	a := sidebarInfoApp(t, "C1", errors.New("boom"))
	_, cmd := a.Update(keyPress('K'))
	a.Update(deliveredMsgs[ChannelInfoLoadedMsg](t, cmd)[0])
	if !strings.Contains(promptText(a), "boom") {
		t.Errorf("prompt:\n%s", promptText(a))
	}
}

// A result landing after the prompt closed, or under another prompt, is dropped.
func TestSidebarK_LateInfoDropped(t *testing.T) {
	a := sidebarInfoApp(t, "C1", nil)
	_, cmd := a.Update(keyPress('K'))
	msg := deliveredMsgs[ChannelInfoLoadedMsg](t, cmd)[0]
	a.Update(keyPress('q'))
	a.Update(msg)
	if a.confirmPrompt.IsVisible() {
		t.Fatal("late result reopened the prompt")
	}
	a.openConfirmPrompt("Quit?", "", nil)
	a.Update(msg)
	if !strings.Contains(promptText(a), "Quit?") {
		t.Errorf("late result replaced another prompt:\n%s", promptText(a))
	}
}

func TestSidebarK_NonConversationRowToasts(t *testing.T) {
	a := sidebarInfoApp(t, "C1", nil)
	a.sidebar.SelectThreadsRow()
	a.Update(keyPress('K'))
	if a.mode != ModeNormal || !strings.Contains(statusbarText(a), noSidebarInfoToast) {
		t.Errorf("mode=%v statusbar=%q", a.mode, statusbarText(a))
	}
}

// Switching workspace closes the info prompt and drops its fetch.
func TestSidebarK_WorkspaceSwitchClosesInfo(t *testing.T) {
	a := sidebarInfoApp(t, "C1", nil)
	_, cmd := a.Update(keyPress('K'))
	msg := deliveredMsgs[ChannelInfoLoadedMsg](t, cmd)[0]
	a.Update(WorkspaceSwitchedMsg{TeamID: "T2"})
	if a.confirmPrompt.IsVisible() || a.mode != ModeNormal {
		t.Fatalf("after switch: prompt visible=%v mode=%v", a.confirmPrompt.IsVisible(), a.mode)
	}
	a.Update(msg)
	if a.confirmPrompt.IsVisible() {
		t.Fatal("late result reopened the prompt")
	}
}

// A switch leaves any other prompt alone.
func TestSidebarK_WorkspaceSwitchKeepsOtherPrompt(t *testing.T) {
	a := sidebarInfoApp(t, "C1", nil)
	a.openConfirmPrompt("Quit?", "", nil)
	a.closeChannelInfo()
	if !a.confirmPrompt.IsVisible() {
		t.Fatal("closeChannelInfo closed another prompt")
	}
}

// A long topic is cut so the purpose still shows.
func TestSidebarK_LongTopicKeepsPurpose(t *testing.T) {
	a := sidebarInfoAppWith(t, "C1", core.ChannelInfo{
		Topic:   strings.Repeat("lorem ipsum dolor sit amet ", 40),
		Purpose: "all hands",
	}, nil)
	_, cmd := a.Update(keyPress('K'))
	a.Update(deliveredMsgs[ChannelInfoLoadedMsg](t, cmd)[0])
	got := promptText(a)
	if !strings.Contains(got, "Topic: lorem") || !strings.Contains(got, "…") || !strings.Contains(got, "Purpose: all hands") {
		t.Errorf("prompt:\n%s", got)
	}
}

func TestFitFields(t *testing.T) {
	long := strings.Repeat("word ", 40) // 10 lines at width 20
	for _, tc := range []struct {
		name   string
		fields []string
		room   int
		want   []int // lines per kept field
	}{
		{"both fit", []string{"short", "short"}, 8, []int{1, 1}},
		{"short gives room to long", []string{long, "short"}, 6, []int{5, 1}},
		{"two long split evenly", []string{long, long}, 6, []int{3, 3}},
		{"odd room", []string{long, long}, 5, []int{2, 3}},
		{"no room drops all", []string{long, "short"}, 0, nil},
		{"one line: shortest kept", []string{long, "short"}, 1, []int{1}},
	} {
		got := fitFields(tc.fields, tc.room, 20)
		var n []int
		for _, f := range got {
			n = append(n, len(f))
		}
		if fmt.Sprint(n) != fmt.Sprint(tc.want) {
			t.Errorf("%s: lines %v, want %v", tc.name, n, tc.want)
		}
	}
}

// A bare usergroup mention shows the group's handle.
func TestSidebarK_UserGroupMention(t *testing.T) {
	a := sidebarInfoAppWith(t, "C1", core.ChannelInfo{Topic: "ask <!subteam^S1>"}, nil)
	a.SetUserGroups(map[string]string{"S1": "eng"})
	_, cmd := a.Update(keyPress('K'))
	a.Update(deliveredMsgs[ChannelInfoLoadedMsg](t, cmd)[0])
	if got := promptText(a); !strings.Contains(got, "Topic: ask @eng") {
		t.Errorf("prompt:\n%s", got)
	}
}
