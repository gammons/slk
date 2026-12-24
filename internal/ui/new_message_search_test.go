package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/core"
)

// userSearchApp is an App in T1 with the new-message picker open over
// alice, bob and carol, whose server people search answers with found
// and records its queries as "query@channel top=[ids]". The finder
// holds DMs with U2 (visited at 100), U3 (300) and U4 (never), an app
// DM and a channel.
func userSearchApp(t *testing.T, found ...core.UserMatch) (*App, *[]string) {
	t.Helper()
	var queries []string
	a := newTestApp(t, withActiveTeam("T1"), withActiveChannel("C1"), withMode(ModeNewMessage),
		withChannelService(core.ChannelServiceFuncs{
			SearchUsers: func(query, currentChannel string, topUsers []string) []core.UserMatch {
				queries = append(queries, fmt.Sprintf("%s@%s top=%v", query, currentChannel, topUsers))
				return found
			},
		}))
	a.channelFinder.SetItems([]core.ChannelFinderItem{
		{ID: "D2", Type: "dm", DMUserID: "U2", LastVisited: 100},
		{ID: "D4", Type: "dm", DMUserID: "U4"},
		{ID: "D3", Type: "dm", DMUserID: "U3", LastVisited: 300},
		{ID: "D5", Type: "app", DMUserID: "B5", LastVisited: 900},
		{ID: "C1", Type: "channel", LastVisited: 800},
	})
	a.channelSearchDebounce = time.Millisecond
	openNewMessagePicker(t, a)
	return a, &queries
}

func TestNewMessagePicker_TypingSearchesTheServerAndListsWhoItFound(t *testing.T) {
	a, queries := userSearchApp(t, core.UserMatch{ID: "U9", DisplayName: "Zed Stranger", Username: "zed"})

	_, cmd := a.Update(keyPress('z'))
	tick := deliveredMsgs[userSearchDebounceMsg](t, cmd)[0]
	_, cmd = a.Update(tick)
	found := deliveredMsgs[RemoteUsersFoundMsg](t, cmd)[0]
	a.Update(found)

	// The hint: DM peers only, most recently visited first.
	if want := "z@C1 top=[U3 U2 U4]"; len(*queries) != 1 || (*queries)[0] != want {
		t.Errorf("searches = %v; want one, %q", *queries, want)
	}
	if got := modalHighlightedRow(t, a.newMessagePicker.View(120)); !strings.Contains(got, "Zed Stranger") {
		t.Errorf("highlighted row = %q; want the person the server found", got)
	}
}

func TestNewMessagePicker_OnlyTheLastKeystrokeSearches(t *testing.T) {
	a, queries := userSearchApp(t)

	_, first := a.Update(keyPress('a'))
	_, second := a.Update(keyPress('l'))
	ticks := deliveredMsgs[userSearchDebounceMsg](t, first, second)
	for _, tick := range ticks {
		if _, cmd := a.Update(tick); cmd != nil {
			a.Update(cmd())
		}
	}
	if len(*queries) != 1 || !strings.HasPrefix((*queries)[0], "al@C1 ") {
		t.Errorf("searches = %v; want one, for al", *queries)
	}
}

func TestNewMessagePicker_DropsAnAnswerFromAnotherWorkspaceOrSession(t *testing.T) {
	a, _ := userSearchApp(t)
	a.Update(keyPress('z'))
	stranger := []core.UserMatch{{ID: "U9", DisplayName: "Zed Stranger", Username: "zed"}}

	a.Update(RemoteUsersFoundMsg{TeamID: "T2", Query: "z", Gen: a.pendingUserSearchGen, Users: stranger})
	a.Update(RemoteUsersFoundMsg{TeamID: "T1", Query: "z", Gen: a.pendingUserSearchGen - 1, Users: stranger})
	if view := a.newMessagePicker.View(120); strings.Contains(view, "Zed Stranger") {
		t.Errorf("a stale answer reached the picker:\n%s", view)
	}

	a.Update(RemoteUsersFoundMsg{TeamID: "T1", Query: "z", Gen: a.pendingUserSearchGen, Users: stranger})
	if view := a.newMessagePicker.View(120); !strings.Contains(view, "Zed Stranger") {
		t.Errorf("the current answer did not reach the picker:\n%s", view)
	}
}

func TestNewMessagePicker_ADismissedPickerDoesNotSearch(t *testing.T) {
	a, _ := userSearchApp(t)
	_, cmd := a.Update(keyPress('z'))
	tick := deliveredMsgs[userSearchDebounceMsg](t, cmd)[0]
	a.Update(keyCode(tea.KeyEscape))
	if _, cmd := a.Update(tick); cmd != nil {
		t.Error("the pause ended after Esc and a search was still issued")
	}
}
