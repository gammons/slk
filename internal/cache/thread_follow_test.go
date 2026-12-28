package cache

import (
	"testing"
	"time"
)

func TestSetThreadSubscriptionActive_TogglesARowAndKeepsItsCursor(t *testing.T) {
	db := setupDBWithWorkspace(t)
	defer db.Close()
	if err := db.UpsertThreadSubscription("T1", "C1", "1.0", "1.5", true); err != nil {
		t.Fatalf("seed: %v", err)
	}

	for _, active := range []bool{false, true} {
		if err := db.SetThreadSubscriptionActive("T1", "C1", "1.0", active); err != nil {
			t.Fatalf("SetThreadSubscriptionActive(%v): %v", active, err)
		}
		got, err := db.IsThreadSubscribed("T1", "C1", "1.0")
		if err != nil {
			t.Fatalf("IsThreadSubscribed: %v", err)
		}
		if got != active {
			t.Errorf("subscribed = %v, want %v", got, active)
		}
		if lastRead, _ := db.GetThreadLastRead("T1", "C1", "1.0"); lastRead != "1.5" {
			t.Errorf("last_read = %q after active=%v, want it kept at 1.5", lastRead, active)
		}
	}
}

// A new row would have no read cursor, so the whole thread would show as
// unread. Slack's thread_subscribed event brings the row and its cursor.
func TestSetThreadSubscriptionActive_NeverCreatesARow(t *testing.T) {
	db := setupDBWithWorkspace(t)
	defer db.Close()

	if err := db.SetThreadSubscriptionActive("T1", "C1", "1.0", true); err != nil {
		t.Fatalf("SetThreadSubscriptionActive: %v", err)
	}

	if got, _ := db.IsThreadSubscribed("T1", "C1", "1.0"); got {
		t.Error("a row was created for a thread the cache had never seen")
	}
}

// A refresh lists what Slack had when it started. The user can follow or
// unfollow a thread before that list is applied, well within a second.
func TestReconcileAsOf_KeepsFollowChangesMadeSince(t *testing.T) {
	db := setupDBWithWorkspace(t)
	defer db.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for ts, active := range map[string]bool{
		"unfollowed since":        true,
		"followed since":          false,
		"unfollowed before":       false,
		"followed before":         true,
		"only read since, listed": false,
		"unsubscribed event":      true,
	} {
		must(db.UpsertThreadSubscription("T1", "C1", ts, "1.5", active))
	}
	started := time.Now()
	must(db.SetThreadSubscriptionActive("T1", "C1", "unfollowed since", false))
	must(db.SetThreadSubscriptionActive("T1", "C1", "followed since", true))
	must(db.SetThreadSubscriptionActive("T1", "C1", "unfollowed since, new to the cache", false))
	must(db.UpdateThreadLastRead("T1", "C1", "only read since, listed", "1.6"))
	must(db.UpsertThreadSubscription("T1", "C1", "unsubscribed event", "1.5", false))
	must(db.UpdateThreadLastRead("T1", "C1", "first seen in a marked event", "1.5"))
	var listed []ThreadSubscription
	for _, ts := range []string{"unfollowed since", "unfollowed since, new to the cache", "unfollowed before", "only read since, listed", "unsubscribed event"} {
		listed = append(listed, ThreadSubscription{ChannelID: "C1", ThreadTS: ts, LastRead: "1.5"})
	}

	must(db.ReconcileThreadSubscriptionsAsOf("T1", listed, started))

	for ts, want := range map[string]bool{
		"unfollowed since":                   false,
		"unfollowed since, new to the cache": false,
		"followed since":                     true,
		"unfollowed before":                  true,
		"followed before":                    false,
		"only read since, listed":            true,
		"unsubscribed event":                 false,
		"first seen in a marked event":       true,
	} {
		if got, _ := db.IsThreadSubscribed("T1", "C1", ts); got != want {
			t.Errorf("%s: subscribed = %v, want %v", ts, got, want)
		}
	}
}

// Unfollowing a thread the cache had not seen leaves a row without a read
// cursor. Following it again must not list it as all unread.
func TestSetThreadSubscriptionActive_FollowWaitsForACursor(t *testing.T) {
	db := setupDBWithWorkspace(t)
	defer db.Close()
	for _, active := range []bool{false, true} {
		if err := db.SetThreadSubscriptionActive("T1", "C1", "1.0", active); err != nil {
			t.Fatal(err)
		}
	}

	if got, _ := db.IsThreadSubscribed("T1", "C1", "1.0"); got {
		t.Error("the thread is listed without a read cursor")
	}
}
