package main

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/gammons/slk/internal/cache"
	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/slack/edge"
	"github.com/slack-go/slack"
	_ "modernc.org/sqlite"
)

const identityTTLTestDays = 7

// ttlResolver builds a batching resolver whose clock is fixed at now.
func ttlResolver(t *testing.T, db *cache.DB, ttlDays int, now time.Time, batcher *fakeBatcher, watch *resolvedWatch) *userResolver {
	t.Helper()
	avc, _ := newReadyAvatarCache(t)
	r := newUserResolver("T1", nil, db, avc, watch.send, batcher, nil)
	r.identityTTL = time.Duration(ttlDays) * 24 * time.Hour
	r.now = func() time.Time { return now }
	return r
}

// newTTLDB is newTestDB plus a seeded named user U1 whose updated_at is
// set to stamp (0: unstamped, as a row written before TTL tracking is).
// The stamp is written through a second connection: UpsertUser and
// UpsertUserFromEdge always stamp a zero one.
func newTTLDB(t *testing.T, stamp int64) *cache.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ttl.db")
	db, err := cache.New(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.UpsertWorkspace(cache.Workspace{ID: "T1", Name: "T"}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertUserFromEdge("T1", cache.EdgeUserUpdate{ID: "U1", Name: "alice", DisplayName: "Old Name"}); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec(`UPDATE users SET updated_at = ? WHERE id = 'U1'`, stamp); err != nil {
		t.Fatal(err)
	}
	return db
}

func assertNoUserFetch(t *testing.T, r *userResolver, batcher *fakeBatcher) {
	t.Helper()
	r.pendingMu.Lock()
	queued := len(r.pending)
	r.pendingMu.Unlock()
	if queued != 0 || len(batcher.calls()) != 0 {
		t.Fatalf("a cached identity was queued for refetch (pending=%d calls=%v)", queued, batcher.calls())
	}
}

func TestIdentityTTL_FreshEntryIsSkipped(t *testing.T) {
	now := time.Now()
	db := newTTLDB(t, now.Add(-(identityTTLTestDays*24-1)*time.Hour).Unix())
	batcher := &fakeBatcher{}
	r := ttlResolver(t, db, identityTTLTestDays, now, batcher, newResolvedWatch(1, nil))

	r.Request("U1")

	assertNoUserFetch(t, r, batcher)
}

func TestIdentityTTL_StaleEntryIsRefetched(t *testing.T) {
	now := time.Now()
	db := newTTLDB(t, now.Add(-(identityTTLTestDays*24+1)*time.Hour).Unix())
	batcher := &fakeBatcher{res: []edge.User{edgeUserRecord("U1", "alice", "New Name", "", "T1", 5, false)}}
	watch := newResolvedWatch(1, nil)
	r := ttlResolver(t, db, identityTTLTestDays, now, batcher, watch)

	r.Request("U1")
	<-watch.done

	u, err := db.GetUser("U1")
	if err != nil {
		t.Fatal(err)
	}
	if u.DisplayName != "New Name" {
		t.Errorf("display name = %q, want the renamed %q", u.DisplayName, "New Name")
	}
	if u.UpdatedAt < now.Add(-time.Minute).Unix() {
		t.Errorf("updated_at = %d, want it re-stamped after the refetch", u.UpdatedAt)
	}
}

func TestIdentityTTL_ZeroNeverRefetches(t *testing.T) {
	now := time.Now()
	db := newTTLDB(t, now.Add(-1000*24*time.Hour).Unix())
	batcher := &fakeBatcher{}
	r := ttlResolver(t, db, 0, now, batcher, newResolvedWatch(1, nil))

	r.Request("U1")

	assertNoUserFetch(t, r, batcher)
}

// A row written before updated_at was stamped counts as fresh, and is
// stamped so it expires one TTL from now rather than refetching on the
// first launch after upgrade.
func TestIdentityTTL_UnstampedRowIsFreshAndStamped(t *testing.T) {
	now := time.Now()
	db := newTTLDB(t, 0)
	batcher := &fakeBatcher{}
	r := ttlResolver(t, db, identityTTLTestDays, now, batcher, newResolvedWatch(1, nil))

	r.Request("U1")

	assertNoUserFetch(t, r, batcher)
	u, _ := db.GetUser("U1")
	if u.UpdatedAt != now.Unix() {
		t.Errorf("updated_at = %d, want the legacy row stamped with now (%d)", u.UpdatedAt, now.Unix())
	}
}

func TestIdentityTTL_BotFreshSkippedStaleRefetched(t *testing.T) {
	now := time.Now()
	const icon = "https://example.com/alice.png"
	for _, tc := range []struct {
		name    string
		age     time.Duration
		refetch bool
	}{
		{"fresh", time.Hour, false},
		{"stale", (identityTTLTestDays*24 + 1) * time.Hour, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newTestDB(t)
			if err := db.UpsertUser(cache.User{ID: "B1/Alice", WorkspaceID: "T1", Name: "Alice", DisplayName: "Alice",
				AvatarURL: icon, IsBot: true, UpdatedAt: now.Add(-tc.age).Unix()}); err != nil {
				t.Fatal(err)
			}
			watch := newResolvedWatch(1, nil)
			r := ttlResolver(t, db, identityTTLTestDays, now, &fakeBatcher{}, watch)
			// The message icon matches the row's, so only age decides.
			r.botIcon = func(string) string { return icon }

			r.RequestBot("B1", "Alice")

			if !tc.refetch {
				if _, busy := r.inflight.Load("B1/Alice"); busy {
					t.Fatal("a fresh bot with an unchanged icon was refetched")
				}
				return
			}
			<-watch.done
			u, _ := db.GetUser("B1/Alice")
			if u.UpdatedAt < now.Add(-time.Minute).Unix() {
				t.Errorf("updated_at = %d, want a fresh stamp after the refetch", u.UpdatedAt)
			}
		})
	}
}

// A known author or mention still gets a freshness check: every path
// that shows a cached name asks the resolver, which refetches a row past
// the TTL while the cached name shows (#78).
func TestIdentityTTL_KnownAuthorIsCheckedForFreshness(t *testing.T) {
	for _, route := range []string{"messageAuthor", "enrichCachedRow", "messageItemFromEvent", "mention"} {
		t.Run(route, func(t *testing.T) {
			now := time.Now()
			db := newTTLDB(t, now.Add(-(identityTTLTestDays*24+1)*time.Hour).Unix())
			batcher := &fakeBatcher{res: []edge.User{edgeUserRecord("U1", "alice", "New Name", "", "T1", 5, false)}}
			watch := newResolvedWatch(1, nil)
			r := ttlResolver(t, db, identityTTLTestDays, now, batcher, watch)
			names := newUserNameStore(map[string]string{"U1": "Old Name"})
			r.names = names
			wctx := &WorkspaceContext{TeamID: "T1", UserNames: names, UserResolver: r}
			router := newWorkspaceRouter()
			router.Add(wctx)
			router.Set(wctx)

			shown := "Old Name"
			switch route {
			case "messageAuthor":
				_, shown = messageAuthor(slack.Message{Msg: slack.Msg{User: "U1"}}, names, db, r)
			case "enrichCachedRow":
				shown = enrichCachedRow(db, "USELF", "C1", cache.Message{TS: "1700000001.000000", WorkspaceID: "T1", UserID: "U1", Text: "hi"}, names, "3:04 PM", "test", router, nil).UserName
			case "messageItemFromEvent":
				h := &rtmEventHandler{db: db, userNames: names, wsCtx: wctx, tsFormat: "3:04 PM"}
				shown = h.messageItemFromEvent("U1", "U1", "", "1700000001.000000", "hi", "", "", false, nil, slack.Blocks{}, nil).UserName
			case "mention":
				resolveMessageMentions(core.MessageItem{Text: "hi <@U1>"}, names, db, r, nil)
			}
			if shown != "Old Name" {
				t.Fatalf("shown name = %q, want the cached %q while the refetch runs", shown, "Old Name")
			}
			select {
			case <-watch.done:
			case <-time.After(2 * time.Second):
				t.Fatal("a known author past the TTL was never refetched")
			}
			if u, _ := db.GetUser("U1"); u.DisplayName != "New Name" {
				t.Errorf("display name = %q, want the refetched %q", u.DisplayName, "New Name")
			}
		})
	}
}

// CheckFresh leaves a fresh known user alone, and remembers it so the
// next sighting skips the users-row read.
func TestIdentityTTL_CheckFreshSkipsFreshUser(t *testing.T) {
	now := time.Now()
	db := newTTLDB(t, now.Add(-time.Hour).Unix())
	batcher := &fakeBatcher{}
	r := ttlResolver(t, db, identityTTLTestDays, now, batcher, newResolvedWatch(1, nil))

	r.CheckFresh("U1")

	assertNoUserFetch(t, r, batcher)
	if _, ok := r.freshUntil.Load("U1"); !ok {
		t.Error("a fresh user was not remembered; every sighting would read its row")
	}
}

// The freshness check goes to the workspace the message came from, not
// the active one: a fetch that finishes after a switch must refresh the
// source workspace's names.
func TestIdentityTTL_KnownAuthorCheckedInSourceWorkspace(t *testing.T) {
	for _, route := range []string{"history", "cache"} {
		t.Run(route, func(t *testing.T) {
			now := time.Now()
			db := newTTLDB(t, now.Add(-(identityTTLTestDays*24+1)*time.Hour).Unix())
			watch := newResolvedWatch(1, nil)
			router := newWorkspaceRouter()
			var workspaces [2]*WorkspaceContext
			var batchers [2]*fakeBatcher
			for i := range workspaces {
				team := fmt.Sprintf("T%d", i+1)
				batchers[i] = &fakeBatcher{res: []edge.User{edgeUserRecord("U1", "alice", "New Name", "", team, 5, false)}}
				names := newUserNameStore(map[string]string{"U1": "Old Name"})
				r := newUserResolver(team, nil, db, nil, watch.send, batchers[i], nil)
				r.names = names
				r.identityTTL = identityTTLTestDays * 24 * time.Hour
				r.now = func() time.Time { return now }
				workspaces[i] = &WorkspaceContext{TeamID: team, UserNames: names, UserResolver: r}
				router.Add(workspaces[i])
			}
			router.Set(workspaces[1]) // the user switched away from T1
			if route == "history" {
				srv := newFakeSlack(t, map[string]string{"/api/auth.test": `{"ok":true,"team_id":"T1","user_id":"USELF"}`})
				client := newTestClient(t, srv.Server)
				if err := client.Connect(context.Background()); err != nil {
					t.Fatal(err)
				}
				convertAndCacheHistory(client, "C1", []slack.Message{{Msg: slack.Msg{Timestamp: "1700000001.000000", User: "U1", Text: "hi"}}}, db, workspaces[0].UserNames, "3:04 PM", router)
			} else {
				enrichCachedRow(db, "USELF", "C1", cache.Message{TS: "1700000001.000000", WorkspaceID: "T1", UserID: "U1", Text: "hi"}, workspaces[0].UserNames, "3:04 PM", "test", router, nil)
			}
			select {
			case <-watch.done:
			case <-time.After(2 * time.Second):
				t.Fatal("the source workspace T1 never refetched its stale author")
			}
			if got := batchers[1].calls(); len(got) != 0 {
				t.Errorf("active T2 refetched T1's author: %v", got)
			}
			if name, _ := workspaces[0].UserNames.Get("U1"); name != "New Name" {
				t.Errorf("source T1 name = %q, want the refetched %q", name, "New Name")
			}
		})
	}
}
