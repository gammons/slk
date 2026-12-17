package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/gammons/slk/internal/ui"
	"github.com/slack-go/slack"
)

// fastUserRetrySleep removes the retry backoff for one test.
func fastUserRetrySleep(t *testing.T) {
	t.Helper()
	old := userResolveRetrySleep
	userResolveRetrySleep = func(context.Context, time.Duration) bool { return true }
	t.Cleanup(func() { userResolveRetrySleep = old })
}

func profileServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

// One transient users.info failure must not leave a live message showing
// the raw user ID for the rest of the session.
func TestResolveOneRetriesTransientFailure(t *testing.T) {
	fastUserRetrySleep(t)
	var calls atomic.Int32
	srv := profileServer(t, func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			http.Error(w, "temporary", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "user": slack.User{
			ID: "U1", Name: "alice", TeamID: "T1",
			Profile: slack.UserProfile{DisplayName: "Alice"},
		}})
	})

	db := newTestDB(t)
	var notices []tea.Msg
	r := newUserResolver("T1", newTestClient(t, srv), db, nil, func(m tea.Msg) {
		notices = append(notices, m)
	}, nil, nil)

	r.resolveOne("U1")

	if got := calls.Load(); got != 2 {
		t.Fatalf("users.info calls = %d, want 2 (the failed try and one retry)", got)
	}
	u, err := db.GetUser("U1")
	if err != nil {
		t.Fatal(err)
	}
	if u.DisplayName != "Alice" {
		t.Fatalf("cached user = %+v, want the retried profile", u)
	}
	found := false
	for _, m := range notices {
		if rm, ok := m.(ui.UserResolvedMsg); ok && rm.UserID == "U1" && rm.DisplayName == "Alice" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no UserResolvedMsg for the retried profile: %+v", notices)
	}
}

// Slack's own refusal is final: retrying user_not_found only costs calls.
func TestResolveOneDoesNotRetryAPIError(t *testing.T) {
	fastUserRetrySleep(t)
	var calls atomic.Int32
	srv := profileServer(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":false,"error":"user_not_found"}`))
	})

	db := newTestDB(t)
	r := newUserResolver("T1", newTestClient(t, srv), db, nil, nil, nil, nil)

	r.resolveOne("U1")

	if got := calls.Load(); got != 1 {
		t.Fatalf("users.info calls = %d, want 1 (a definitive refusal is not retried)", got)
	}
}
