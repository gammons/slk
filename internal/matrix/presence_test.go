//go:build goolm && sqlite_fts5

package matrix

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"maunium.net/go/mautrix"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ui"
)

type presenceRequest struct {
	method string
	path   string
	body   map[string]any
}

func newPresenceFixture(t *testing.T, handle http.HandlerFunc) (*deliveryFixture, <-chan presenceRequest) {
	t.Helper()
	f := newDeliveryFixture(t)
	reqs := make(chan presenceRequest, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &body)
		}
		reqs <- presenceRequest{method: r.Method, path: r.URL.Path, body: body}
		if handle != nil {
			handle(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}"))
	}))
	t.Cleanup(srv.Close)
	cli, err := mautrix.NewClient(srv.URL, dlvMe, "token")
	if err != nil {
		t.Fatal(err)
	}
	cli.DefaultHTTPRetries = 0
	f.b.cli.Client = cli
	return f, reqs
}

func awaitPresenceRequests(t *testing.T, reqs <-chan presenceRequest, n int) []presenceRequest {
	t.Helper()
	got := make([]presenceRequest, 0, n)
	for range n {
		select {
		case req := <-reqs:
			got = append(got, req)
		case <-time.After(2 * time.Second):
			t.Fatalf("got %d Matrix requests, want %d", len(got), n)
		}
	}
	return got
}

func findPresenceRequest(t *testing.T, reqs []presenceRequest, method, suffix string) presenceRequest {
	t.Helper()
	for _, req := range reqs {
		if req.method == method && strings.HasSuffix(req.path, suffix) {
			return req
		}
	}
	t.Fatalf("no %s request ending in %q among %+v", method, suffix, reqs)
	return presenceRequest{}
}

func TestMatrixPresenceMapping(t *testing.T) {
	tests := []struct {
		name   string
		action core.PresenceAction
		want   string
		ok     bool
	}{
		{"active", core.PresenceSetActive, "online", true},
		{"end dnd", core.PresenceEndDND, "online", true},
		{"away", core.PresenceSetAway, "unavailable", true},
		{"snooze", core.PresenceSnooze, "unavailable", true},
		{"offline", core.PresenceSetOffline, "offline", true},
		{"custom status", core.PresenceSetCustom, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			presence, ok := matrixPresence(tt.action)
			if ok != tt.ok || string(presence) != tt.want {
				t.Errorf("matrixPresence(%v) = (%q, %v), want (%q, %v)", tt.action, presence, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestMatrixStatusComposition(t *testing.T) {
	if got := statusGlyph(":coffee:"); got != "☕" {
		t.Errorf("statusGlyph(:coffee:) = %q, want ☕", got)
	}
	if got := statusGlyph(":definitely_not_an_emoji:"); got != "" {
		t.Errorf("unknown shortcode glyph = %q, want empty", got)
	}

	msg, fields := matrixStatus("On a break", "☕")
	if msg != "☕ On a break" {
		t.Errorf("status_msg = %q, want %q", msg, "☕ On a break")
	}
	if fields["text"] != "On a break" || fields["emoji"] != "☕" || len(fields) != 2 {
		t.Errorf("m.status fields = %+v", fields)
	}

	msg, fields = matrixStatus("Busy", "")
	if msg != "Busy" || fields != nil {
		t.Errorf("text-only status = (%q, %+v), want (Busy, nil)", msg, fields)
	}
}

func awaitMsgs(t *testing.T, f *deliveryFixture, n int) []tea.Msg {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if msgs := f.msgs(); len(msgs) >= n {
			return msgs
		}
		time.Sleep(10 * time.Millisecond)
	}
	return f.msgs()
}

func TestSetCustomStatusPublishesMatrixStatusAndEcho(t *testing.T) {
	f, reqs := newPresenceFixture(t, nil)
	expires := time.Now().Add(time.Hour).Unix()
	f.b.setCustomStatus("On a break", ":coffee:", expires)

	sent := awaitMsgs(t, f, 1)
	if len(sent) != 1 {
		t.Fatalf("emitted %d messages, want 1", len(sent))
	}
	got, ok := sent[0].(ui.UserStatusChangeMsg)
	if !ok {
		t.Fatalf("emitted %T, want UserStatusChangeMsg", sent[0])
	}
	if got.UserID != string(dlvMe) || got.Text != "On a break" || got.Emoji != ":coffee:" {
		t.Errorf("status echo = %+v", got)
	}
	if want := time.Unix(expires, 0); !got.Expires.Equal(want) {
		t.Errorf("expiry = %v, want %v", got.Expires, want)
	}

	httpReqs := awaitPresenceRequests(t, reqs, 2)
	presence := findPresenceRequest(t, httpReqs, http.MethodPut, "/presence/@me:example.com/status")
	if presence.body["status_msg"] != "☕ On a break" {
		t.Errorf("presence body = %+v", presence.body)
	}
	if presence.body["presence"] == "" {
		t.Errorf("presence is required by Matrix, got %+v", presence.body)
	}
	field := findPresenceRequest(t, httpReqs, http.MethodPut, "/m.status")
	status, _ := field.body["m.status"].(map[string]any)
	if status["text"] != "On a break" || status["emoji"] != "☕" {
		t.Errorf("m.status body = %+v", field.body)
	}
}

func TestSetCustomStatusTextOnlyDeletesMSC4426Field(t *testing.T) {
	f, reqs := newPresenceFixture(t, nil)
	f.b.setCustomStatus("Busy", "", 0)
	httpReqs := awaitPresenceRequests(t, reqs, 2)

	presence := findPresenceRequest(t, httpReqs, http.MethodPut, "/presence/@me:example.com/status")
	if presence.body["status_msg"] != "Busy" {
		t.Errorf("presence body = %+v", presence.body)
	}
	if presence.body["presence"] == "" {
		t.Errorf("presence is required by Matrix, got %+v", presence.body)
	}
	findPresenceRequest(t, httpReqs, http.MethodDelete, "/m.status")
}

func TestSetPresenceDoesNotBlockUI(t *testing.T) {
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()

	f, reqs := newPresenceFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}"))
	})

	done := make(chan struct{})
	go func() {
		f.b.setPresence(core.PresenceSetAway, 0)
		close(done)
	}()
	awaitPresenceRequests(t, reqs, 1)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("setPresence blocked on the Matrix request")
	}
	unblock()
}

func TestSetPresenceWFHUsesExistingPreset(t *testing.T) {
	f, _ := newPresenceFixture(t, nil)
	f.b.setPresence(core.PresenceSetWFH, 0)

	sent := awaitMsgs(t, f, 1)
	if len(sent) != 1 {
		t.Fatalf("emitted %d messages, want 1", len(sent))
	}
	got, ok := sent[0].(ui.UserStatusChangeMsg)
	if !ok {
		t.Fatalf("emitted %T, want UserStatusChangeMsg", sent[0])
	}
	if got.Text != "Working from home" || got.Emoji != ":house:" {
		t.Errorf("WFH echo = %+v", got)
	}
	if got.Expires.IsZero() || got.Expires.Hour() != 23 {
		t.Errorf("WFH expiry = %v, want end of local day", got.Expires)
	}
}
