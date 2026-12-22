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
