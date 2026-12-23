package main

import (
	"context"
	"errors"
	"testing"
)

type fakeThreadFollower struct {
	err     error
	follows []bool
}

func (f *fakeThreadFollower) SetThreadFollowed(_ context.Context, _, _ string, follow bool) error {
	f.follows = append(f.follows, follow)
	return f.err
}

// Slack's thread_unsubscribed event may not arrive, so the accepted call
// itself has to take the thread out of the Threads list.
func TestSetThreadFollowed_UnfollowDropsTheThreadLocally(t *testing.T) {
	db := newTestDB(t)
	if err := db.UpsertThreadSubscription("T1", "C1", "1.0", "1.5", true); err != nil {
		t.Fatalf("seed: %v", err)
	}
	f := &fakeThreadFollower{}

	if err := setThreadFollowed(context.Background(), f, db, "T1", "C1", "1.0", false); err != nil {
		t.Fatalf("setThreadFollowed: %v", err)
	}

	if len(f.follows) != 1 || f.follows[0] {
		t.Fatalf("Slack calls = %v, want one unfollow", f.follows)
	}
	if got, _ := db.IsThreadSubscribed("T1", "C1", "1.0"); got {
		t.Error("the thread is still subscribed locally after Slack accepted the unfollow")
	}
}

func TestSetThreadFollowed_RefusalChangesNothingLocally(t *testing.T) {
	db := newTestDB(t)
	if err := db.UpsertThreadSubscription("T1", "C1", "1.0", "1.5", true); err != nil {
		t.Fatalf("seed: %v", err)
	}
	f := &fakeThreadFollower{err: errors.New("subscriptions.thread.remove: team_is_restricted")}

	if err := setThreadFollowed(context.Background(), f, db, "T1", "C1", "1.0", false); err == nil {
		t.Fatal("want Slack's refusal returned, got nil")
	}

	if got, _ := db.IsThreadSubscribed("T1", "C1", "1.0"); !got {
		t.Error("the thread was dropped locally although Slack refused")
	}
}
