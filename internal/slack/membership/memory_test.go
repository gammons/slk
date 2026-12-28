package membership

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/gammons/slk/internal/cache"
)

func seedMembership(t *testing.T, db *cache.DB, channelID string, ids ...string) {
	t.Helper()
	if err := db.ReplaceChannelMembers("T1", channelID, ids, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
}

func checkMembershipPush(t *testing.T, got capturedPush, channelID string, ids ...string) {
	t.Helper()
	slices.Sort(got.memberIDs)
	if got.channelID != channelID || !slices.Equal(got.memberIDs, ids) {
		t.Errorf("pushed %s %v, want %s %v", got.channelID, got.memberIDs, channelID, ids)
	}
}

func checkSyncMembershipPush(t *testing.T, sink *captureSink, channelID string, ids ...string) {
	t.Helper()
	select {
	case got := <-sink.pushed:
		checkMembershipPush(t, got, channelID, ids...)
	default:
		t.Errorf("no synchronous membership snapshot for %s", channelID)
	}
}

func fillMembershipCache(t *testing.T, mgr *Manager, sink *captureSink, db *cache.DB, from, to int) {
	t.Helper()
	for i := from; i < to; i++ {
		channelID := fmt.Sprintf("C%02d", i)
		seedMembership(t, db, channelID, "U_SAVED")
		mgr.EnsureFresh(context.Background(), channelID)
		checkSyncMembershipPush(t, sink, channelID, "U_SAVED")
	}
}

func TestMembershipReusesHotSetsAndReloadsEvictedSets(t *testing.T) {
	mgr, api, sink, db := newManagerForTest(t)
	defer db.Close()
	ctx := context.Background()
	fillMembershipCache(t, mgr, sink, db, 0, 20)

	// Distinguish reuse from a SQLite reload by changing only the stored rows.
	seedMembership(t, db, "C00", "U_DISK")
	seedMembership(t, db, "C01", "U_DISK")
	mgr.EnsureFresh(ctx, "C00")
	checkSyncMembershipPush(t, sink, "C00", "U_SAVED")

	fillMembershipCache(t, mgr, sink, db, 20, 21)
	mgr.EnsureFresh(ctx, "C00")
	checkSyncMembershipPush(t, sink, "C00", "U_SAVED")
	mgr.EnsureFresh(ctx, "C01")
	checkSyncMembershipPush(t, sink, "C01", "U_DISK")

	if calls := api.callCount(); calls != 0 {
		t.Errorf("fresh SQLite snapshots caused %d Slack requests", calls)
	}
}

func TestColdMembershipEventsDoNotEvictVisitedSets(t *testing.T) {
	mgr, api, sink, db := newManagerForTest(t)
	defer db.Close()
	fillMembershipCache(t, mgr, sink, db, 0, 20)
	seedMembership(t, db, "C00", "U_DISK")
	seedMembership(t, db, "COLD", "U_LEFT", "U_STAY")

	mgr.ApplyJoin("COLD", "U_JOINED")
	checkSyncMembershipPush(t, sink, "COLD", "U_JOINED", "U_LEFT", "U_STAY")
	mgr.ApplyLeave("COLD", "U_LEFT")

	mgr.EnsureFresh(context.Background(), "C00")
	checkSyncMembershipPush(t, sink, "C00", "U_SAVED")
	mgr.EnsureFresh(context.Background(), "COLD")
	checkSyncMembershipPush(t, sink, "COLD", "U_JOINED", "U_STAY")
	if calls := api.callCount(); calls != 0 {
		t.Errorf("live updates to fresh SQLite snapshots caused %d Slack requests", calls)
	}
}

type membershipAPIFunc func(context.Context, string) ([]string, error)

func (f membershipAPIFunc) GetUsersInConversation(ctx context.Context, channelID string) ([]string, error) {
	return f(ctx, channelID)
}

func TestMembershipFetchPublishesAfterEvictionAndKeepsLiveChanges(t *testing.T) {
	mgr, _, sink, db := newManagerForTest(t)
	defer db.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started, release := make(chan struct{}, 1), make(chan struct{})
	mgr.api = membershipAPIFunc(func(ctx context.Context, _ string) ([]string, error) {
		started <- struct{}{}
		select {
		case <-release:
			return []string{"U_FETCHED", "U_LEFT"}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	seedMembership(t, db, "C00", "U_LEFT", "U_SAVED")
	mgr.ForceStale("C00")
	mgr.EnsureFresh(ctx, "C00")
	checkSyncMembershipPush(t, sink, "C00", "U_LEFT", "U_SAVED")
	<-started

	fillMembershipCache(t, mgr, sink, db, 1, 21)
	seedMembership(t, db, "C01", "U_DISK")
	mgr.ApplyJoin("C00", "U_JOINED")
	checkSyncMembershipPush(t, sink, "C00", "U_JOINED", "U_LEFT", "U_SAVED")
	mgr.ApplyLeave("C00", "U_LEFT")
	close(release)

	checkMembershipPush(t, <-sink.pushed, "C00", "U_FETCHED", "U_JOINED")
	mgr.EnsureFresh(ctx, "C01")
	checkSyncMembershipPush(t, sink, "C01", "U_SAVED")
	mgr.EnsureFresh(ctx, "C00")
	checkSyncMembershipPush(t, sink, "C00", "U_FETCHED", "U_JOINED")
	ids, err := db.ListChannelMembers("T1", "C00")
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []string{"U_FETCHED", "U_JOINED"}) {
		t.Errorf("stored membership = %v, want [U_FETCHED U_JOINED]", ids)
	}
}
