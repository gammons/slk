package cache

import "testing"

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
// unfollow a thread before that list is applied.
func TestReconcileAsOf_KeepsFollowChangesMadeSince(t *testing.T) {
	db := setupDBWithWorkspace(t)
	defer db.Close()
	const started = 2000
	seed := func(ts string, active bool, updatedAt int64) {
		t.Helper()
		if err := db.UpsertThreadSubscription("T1", "C1", ts, "1.5", active); err != nil {
			t.Fatalf("seed: %v", err)
		}
		if _, err := db.conn.Exec(`UPDATE thread_subscriptions SET updated_at=? WHERE thread_ts=?`, updatedAt, ts); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	seed("unfollowed since", false, started+1)
	seed("followed since", true, started+1)
	seed("unfollowed before", false, started)
	seed("followed before", true, started)
	listed := []ThreadSubscription{
		{ChannelID: "C1", ThreadTS: "unfollowed since", LastRead: "1.5"},
		{ChannelID: "C1", ThreadTS: "unfollowed before", LastRead: "1.5"},
	}

	if err := db.ReconcileThreadSubscriptionsAsOf("T1", listed, started); err != nil {
		t.Fatalf("ReconcileThreadSubscriptionsAsOf: %v", err)
	}

	for ts, want := range map[string]bool{
		"unfollowed since":  false,
		"followed since":    true,
		"unfollowed before": true,
		"followed before":   false,
	} {
		if got, _ := db.IsThreadSubscribed("T1", "C1", ts); got != want {
			t.Errorf("%s: subscribed = %v, want %v", ts, got, want)
		}
	}
}
