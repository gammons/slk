// internal/ui/activity_clear_test.go
//
// Clearing an Activity item (c): it leaves the list at once, and comes
// back if Slack refuses.
package ui

import (
	"errors"
	"strings"
	"testing"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ids"
)

// activityClearApp returns an App showing items in the Activity view. It
// records the keys of the items it asks Slack to clear and answers each
// with err; a refetch returns the items again.
func activityClearApp(t *testing.T, err error, items ...core.ActivityItem) (*App, *[]string) {
	t.Helper()
	a, _ := activityReadApp(t, nil, items...)
	cleared := &[]string{}
	a.SetActivityService(core.NewActivityService(core.ActivityServiceFuncs{
		Fetch: func(team ids.TeamID, _ int, _ bool) core.Msg {
			return ActivityListLoadedMsg{TeamID: string(team), Items: items}
		},
		Clear: func(team ids.TeamID, it core.ActivityItem) core.Cmd {
			*cleared = append(*cleared, it.Key)
			return func() core.Msg { return ActivityClearedMsg{TeamID: string(team), Item: it, Err: err} }
		},
	}))
	return a, cleared
}

func activityKeys(a *App) string {
	var keys []string
	for _, it := range a.activityView.Items() {
		keys = append(keys, it.Key)
	}
	return strings.Join(keys, " ")
}

// The next item moves under the cursor, so pressing c again clears down
// the list.
func TestActivityC_ClearsTheSelectedItemAndStaysInPlace(t *testing.T) {
	a, cleared := activityClearApp(t, nil, unreadMention("k1"), unreadMention("k2"), unreadMention("k3"))
	a.Update(keyPress('j'))

	a.Update(keyPress('c'))

	if len(*cleared) != 1 || (*cleared)[0] != "k2" {
		t.Fatalf("cleared = %v, want only k2", *cleared)
	}
	if got := activityKeys(a); got != "k1 k3" {
		t.Errorf("list = %q, want k1 k3", got)
	}
	if it := selectedActivity(t, a); it.Key != "k3" {
		t.Errorf("selected = %q, want k3", it.Key)
	}
	if n := a.sidebar.ActivityUnreadCount(); n != 2 {
		t.Errorf("badge = %d, want 2", n)
	}
}

func TestActivityC_ReadItemLeavesTheBadge(t *testing.T) {
	read := unreadMention("k1")
	read.IsUnread = false
	a, _ := activityClearApp(t, nil, read, unreadMention("k2"))

	a.Update(keyPress('c'))

	if n := a.sidebar.ActivityUnreadCount(); n != 1 {
		t.Errorf("badge = %d after clearing a read item, want 1", n)
	}
}

func TestActivityC_RefusalBringsTheItemBack(t *testing.T) {
	a, _ := activityClearApp(t, errors.New("invalid_arguments"), unreadMention("k1"), unreadMention("k2"))
	_, cmd := a.Update(keyPress('c'))

	_, cmd = a.Update(deliveredMsgs[ActivityClearedMsg](t, cmd)[0])

	if n := a.sidebar.ActivityUnreadCount(); n != 2 {
		t.Errorf("badge = %d after a refused clear, want 2", n)
	}
	if got := statusbarText(a); !strings.Contains(got, "Couldn't clear activity item: invalid_arguments") {
		t.Errorf("status bar = %q, want the failure toast", got)
	}
	a.Update(deliveredMsgs[ActivityListLoadedMsg](t, cmd)[0])
	if got := activityKeys(a); got != "k1 k2" {
		t.Errorf("list = %q after a refused clear, want k1 k2", got)
	}
}

// A reload Slack answered before it processed the clear still lists the
// item.
func TestActivityC_ReloadDuringTheClearDoesNotKeepTheItem(t *testing.T) {
	a, _ := activityClearApp(t, nil, unreadMention("k1"), unreadMention("k2"))
	_, cmd := a.Update(keyPress('c'))
	a.Update(ActivityListLoadedMsg{TeamID: "T1", Items: []core.ActivityItem{unreadMention("k1"), unreadMention("k2")}})

	a.Update(deliveredMsgs[ActivityClearedMsg](t, cmd)[0])

	if got := activityKeys(a); got != "k2" {
		t.Errorf("list = %q, want k2", got)
	}
}

func TestActivityC_EmptyListIsNoOp(t *testing.T) {
	a, cleared := activityClearApp(t, nil)
	if _, cmd := a.Update(keyPress('c')); cmd != nil || len(*cleared) != 0 {
		t.Errorf("c on an empty list: command %v, cleared %v; want neither", cmd != nil, *cleared)
	}
}

// Matrix has no such call: the item must not vanish as if it did.
func TestActivityC_UnavailableBackendKeepsTheItem(t *testing.T) {
	a, _ := activityReadApp(t, nil, unreadMention("k1"))

	a.Update(keyPress('c'))

	if got := activityKeys(a); got != "k1" {
		t.Errorf("list = %q, want k1 kept", got)
	}
	if got := statusbarText(a); !strings.Contains(got, "Clearing activity is not available here") {
		t.Errorf("status bar = %q, want the unavailable toast", got)
	}
}
