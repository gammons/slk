// internal/ui/activity_clear_test.go
//
// Clearing an Activity item (c): it leaves the list at once, and comes
// back if Slack refuses.
package ui

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ids"
)

// activityClearApp returns an App showing items in the Activity view. It
// records the keys of the items it asks Slack to clear and answers each
// with err.
func activityClearApp(t *testing.T, err error, items ...core.ActivityItem) (*App, *[]string) {
	t.Helper()
	a, _ := activityReadApp(t, nil, items...)
	cleared := &[]string{}
	a.SetActivityService(core.NewActivityService(core.ActivityServiceFuncs{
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

// Nothing is fetched to bring it back: when the clear failed because the
// connection is down, a reload would fail too.
func TestActivityC_RefusalBringsTheItemBack(t *testing.T) {
	newest, middle, oldest := unreadMention("k3"), unreadMention("k2"), unreadMention("k1")
	newest.FeedTS, middle.FeedTS, oldest.FeedTS = "3.0", "2.0", "1.0"
	a, _ := activityClearApp(t, errors.New("invalid_arguments"), newest, middle, oldest)
	a.Update(keyPress('j'))
	_, cmd := a.Update(keyPress('c'))

	a.Update(deliveredMsgs[ActivityClearedMsg](t, cmd)[0])

	if got := activityKeys(a); got != "k3 k2 k1" {
		t.Errorf("list = %q after a refused clear, want k3 k2 k1", got)
	}
	if it := selectedActivity(t, a); it.Key != "k1" {
		t.Errorf("selected = %q, want the cursor left on k1", it.Key)
	}
	if n := a.sidebar.ActivityUnreadCount(); n != 3 {
		t.Errorf("badge = %d after a refused clear, want 3", n)
	}
	if got := statusbarText(a); !strings.Contains(got, "Couldn't clear activity item: invalid_arguments") {
		t.Errorf("status bar = %q, want the failure toast", got)
	}
}

// Slack filters the unread-only list, so nothing would take a read item
// off it again.
func TestActivityC_RefusalKeepsAReadItemOffTheUnreadList(t *testing.T) {
	read := unreadMention("k1")
	read.IsUnread = false
	a, _ := activityClearApp(t, errors.New("invalid_arguments"), read, unreadMention("k2"))
	_, cmd := a.Update(keyPress('c'))
	a.Update(ActivityToggleUnreadMsg{})
	a.Update(ActivityListLoadedMsg{TeamID: "T1", Items: []core.ActivityItem{unreadMention("k2")}})

	a.Update(deliveredMsgs[ActivityClearedMsg](t, cmd)[0])

	if got := activityKeys(a); got != "k2" {
		t.Errorf("unread-only list = %q after a refused clear, want k2", got)
	}
}

// Slack can answer a reload from before the clear, and that answer can
// arrive before or after the clear's own.
func TestActivityC_OlderListDoesNotBringTheItemBack(t *testing.T) {
	older := ActivityListLoadedMsg{TeamID: "T1", Items: []core.ActivityItem{unreadMention("k1"), unreadMention("k2")}}
	for _, listFirst := range []bool{true, false} {
		a, _ := activityClearApp(t, nil, older.Items...)
		_, cmd := a.Update(keyPress('c'))
		cleared := deliveredMsgs[ActivityClearedMsg](t, cmd)[0]

		if listFirst {
			a.Update(older)
			a.Update(cleared)
		} else {
			a.Update(cleared)
			a.Update(older)
		}

		if got := activityKeys(a); got != "k2" {
			t.Errorf("list first = %v: list = %q, want k2", listFirst, got)
		}
	}
}

// feedApp is activityClearApp with a feed Slack answers from: whatever
// *feed holds when a request runs.
func feedApp(t *testing.T, items ...core.ActivityItem) (a *App, feed *[]core.ActivityItem) {
	t.Helper()
	a, _ = activityClearApp(t, nil, items...)
	feed = &items
	a.SetActivityService(core.NewActivityService(core.ActivityServiceFuncs{
		Fetch: func(team ids.TeamID, _ int, _ bool) core.Msg {
			return ActivityListLoadedMsg{TeamID: string(team), Items: *feed}
		},
		Clear: func(team ids.TeamID, it core.ActivityItem) core.Cmd {
			return func() core.Msg { return ActivityClearedMsg{TeamID: string(team), Item: it} }
		},
	}))
	return a, feed
}

// answer runs the list request msg makes and returns Slack's answer,
// which the test delivers when it likes.
func answer(t *testing.T, a *App, msg tea.Msg) ActivityListLoadedMsg {
	t.Helper()
	_, cmd := a.Update(msg)
	return deliveredMsgs[ActivityListLoadedMsg](t, cmd)[0]
}

func clearSelected(t *testing.T, a *App) {
	t.Helper()
	_, cmd := a.Update(keyPress('c'))
	a.Update(deliveredMsgs[ActivityClearedMsg](t, cmd)[0])
}

// The unread-only list never has a read item, so its absence there says
// nothing about whether an answer from before the clear is still to come.
func TestActivityC_UnreadOnlyListDoesNotForgetTheClear(t *testing.T) {
	read := unreadMention("k1")
	read.IsUnread = false
	a, feed := feedApp(t, read, unreadMention("k2"))
	beforeClear := answer(t, a, ActivityViewActivatedMsg{})
	clearSelected(t, a)
	*feed = []core.ActivityItem{unreadMention("k2")}

	a.Update(answer(t, a, ActivityToggleUnreadMsg{}))
	a.Update(beforeClear)

	if got := activityKeys(a); got != "k2" {
		t.Errorf("list = %q, want k2", got)
	}
}

// New activity can bring an item back while its clear is still pending, and
// the user can clear that too. The first answer says nothing about the
// second clear.
func TestActivityC_FirstAnswerDoesNotConfirmASecondClear(t *testing.T) {
	first := unreadMention("k1")
	again := first
	again.FeedTS = "9.9"
	a, feed := feedApp(t, first, unreadMention("k2"))
	_, clearFirst := a.Update(keyPress('c'))
	*feed = []core.ActivityItem{again, unreadMention("k2")}
	a.Update(answer(t, a, ActivityViewActivatedMsg{}))
	for selectedActivity(t, a).Key != "k1" {
		a.Update(keyPress('k'))
	}
	a.Update(keyPress('c'))

	a.Update(deliveredMsgs[ActivityClearedMsg](t, clearFirst)[0])
	a.Update(answer(t, a, ActivityViewActivatedMsg{})) // Slack still has it

	if got := activityKeys(a); got != "k2" {
		t.Errorf("list = %q, want k2: the second clear is still pending", got)
	}
}

// Slack may answer two requests in either order; the later one stands.
func TestActivityList_OlderAnswerDoesNotReplaceANewerOne(t *testing.T) {
	a, feed := feedApp(t, unreadMention("k1"))
	older := answer(t, a, ActivityViewActivatedMsg{})
	*feed = []core.ActivityItem{unreadMention("k2"), unreadMention("k1")}

	a.Update(answer(t, a, ActivityViewActivatedMsg{}))
	a.Update(older)

	if got := activityKeys(a); got != "k2 k1" {
		t.Errorf("list = %q, want the newer k2 k1", got)
	}
}

// A new reply puts a cleared thread back in the feed under the same key,
// and so does undoing the clear in another client.
func TestActivityC_ItemSlackBringsBackIsShown(t *testing.T) {
	newer := unreadMention("k1")
	newer.FeedTS = "9.9"
	for name, back := range map[string]core.ActivityItem{"new activity": newer, "uncleared elsewhere": unreadMention("k1")} {
		t.Run(name, func(t *testing.T) {
			a, feed := feedApp(t, unreadMention("k1"), unreadMention("k2"))
			clearSelected(t, a)
			*feed = []core.ActivityItem{back, unreadMention("k2")}

			a.Update(answer(t, a, ActivityViewActivatedMsg{}))

			if got := activityKeys(a); got != "k1 k2" {
				t.Errorf("list = %q, want k1 k2", got)
			}
		})
	}
}

// The mark-unread that is still in flight belongs to an item that is
// gone, so its failure has no badge change left to undo.
func TestActivityC_FailedReadChangeAfterwardsLeavesTheBadge(t *testing.T) {
	read := unreadMention("k1")
	read.IsUnread = false
	a, _ := activityClearApp(t, nil, read, unreadMention("k2"))
	a.Update(keyPress('U'))
	_, cmd := a.Update(keyPress('c'))
	a.Update(deliveredMsgs[ActivityClearedMsg](t, cmd)[0])

	a.Update(ActivityReadSetMsg{TeamID: "T1", Key: "k1", Read: false, Err: errors.New("ratelimited")})

	if n := a.sidebar.ActivityUnreadCount(); n != 1 {
		t.Errorf("badge = %d, want 1 for k2", n)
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
