package slackclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/slack-go/slack"
)

// uuidRe is declared in forward_test.go; reused here.

// assertDraftForm compares a draft form with a capture: same fields,
// same values, nothing extra. Fields in shapes are checked against
// their pattern instead (client_msg_id is random).
func assertDraftForm(t *testing.T, got url.Values, capture string, shapes map[string]*regexp.Regexp) {
	t.Helper()
	want := capturedForm(t, capture)
	for k := range want {
		if re, ok := shapes[k]; ok {
			if !re.MatchString(got.Get(k)) {
				t.Errorf("%s = %q, want shape %s", k, got.Get(k), re)
			}
			continue
		}
		if got.Get(k) != want.Get(k) {
			t.Errorf("%s =\n  %q\nwant\n  %q", k, got.Get(k), want.Get(k))
		}
	}
	for k := range got {
		if _, ok := want[k]; !ok {
			t.Errorf("unexpected field %s=%q (not in %s)", k, got.Get(k), capture)
		}
	}
}

func TestDraftForms_MatchCaptures(t *testing.T) {
	w := DraftWrite{ChannelID: "C0EXAMPLE01", Text: "draft text 1", Edited: time.UnixMilli(1795617838196)}
	create, err := createDraftForm(w, newClientMsgID())
	if err != nil {
		t.Fatal(err)
	}
	assertDraftForm(t, create, "drafts_create_autosave.json", map[string]*regexp.Regexp{"client_msg_id": uuidRe})

	update, err := updateDraftForm("Dr0EXAMPLE01", w)
	if err != nil {
		t.Fatal(err)
	}
	assertDraftForm(t, update, "drafts_update_autosave.json", nil)
}

// A thread destination carries thread_ts and broadcast:false, in the
// order drafts.list reports them.
func TestDraftForms_ThreadDestination(t *testing.T) {
	f, err := createDraftForm(DraftWrite{ChannelID: "C1", ThreadTS: "10.5", Text: "x"}, "id")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := f.Get("destinations"), `[{"channel_id":"C1","thread_ts":"10.5","broadcast":false}]`; got != want {
		t.Errorf("destinations = %s, want %s", got, want)
	}
}

// drafts.list's kinds, as captured, classify as the spec's table says.
func TestDraft_KindsFromCapture(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "drafts_list.json"))
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Response struct {
			Drafts []Draft `json:"drafts"`
		} `json:"response"`
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	d := c.Response.Drafts
	if len(d) != 6 {
		t.Fatalf("got %d drafts, want 6", len(d))
	}
	want := []struct{ attached, writable bool }{
		{true, true},   // channel
		{true, true},   // thread with a user mention
		{true, true},   // Slackbot DM (user_ids USLACK)
		{true, true},   // DM thread
		{false, false}, // unaddressed "New message"
		{false, false}, // stashed "Save as draft"
	}
	for i, w := range want {
		if d[i].Attached() != w.attached || d[i].Writable() != w.writable {
			t.Errorf("draft %d: attached=%v writable=%v, want %v %v", i, d[i].Attached(), d[i].Writable(), w.attached, w.writable)
		}
	}
	if d[1].Destinations[0].ThreadTS == "" || len(d[1].Blocks.BlockSet) != 1 {
		t.Errorf("thread draft decoded as %+v", d[1])
	}
	scheduled := d[0]
	scheduled.DateScheduled = 1
	files := d[0]
	files.FileIDs = []string{"F1"}
	if scheduled.Writable() || files.Writable() {
		t.Error("a scheduled draft or one with files must not be writable")
	}
}

// draftServer answers drafts.* with the bodies given per method, in
// order, and records every form it received.
type draftServer struct {
	mu     sync.Mutex
	bodies map[string][]string
	forms  map[string][]url.Values
}

func newDraftServer(t *testing.T, bodies map[string][]string) (*Client, *draftServer) {
	t.Helper()
	ds := &draftServer{bodies: bodies, forms: map[string][]url.Values{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		method := filepath.Base(r.URL.Path)
		ds.mu.Lock()
		defer ds.mu.Unlock()
		ds.forms[method] = append(ds.forms[method], r.PostForm)
		queue := ds.bodies[method]
		if len(queue) == 0 {
			t.Errorf("unexpected call to %s", method)
			_, _ = w.Write([]byte(`{"ok":false,"error":"unexpected"}`))
			return
		}
		body := queue[0]
		if len(queue) > 1 {
			ds.bodies[method] = queue[1:]
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return newTestClient(srv), ds
}

func TestListDrafts_PagesByNextTS(t *testing.T) {
	c, ds := newDraftServer(t, map[string][]string{"drafts.list": {
		`{"ok":true,"has_more":true,"drafts":[{"id":"Dr1","last_updated_ts":"3.0"},{"id":"Dr2","last_updated_ts":"2.0"}]}`,
		`{"ok":true,"has_more":false,"drafts":[{"id":"Dr2","last_updated_ts":"2.0"},{"id":"Dr3","last_updated_ts":"1.0"}]}`,
	}})
	got, err := c.ListDrafts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].ID != "Dr1" || got[2].ID != "Dr3" {
		t.Fatalf("drafts = %+v, want Dr1 Dr2 Dr3 (Dr2 once)", got)
	}
	forms := ds.forms["drafts.list"]
	if len(forms) != 2 {
		t.Fatalf("%d list calls, want 2", len(forms))
	}
	if forms[0].Get("is_active") != "true" || forms[0].Get("limit") != "25" || forms[0].Has("next_ts") {
		t.Errorf("first page form = %v", forms[0])
	}
	if forms[1].Get("next_ts") != "2.0" {
		t.Errorf("second page next_ts = %q, want 2.0", forms[1].Get("next_ts"))
	}
}

// A server that keeps saying has_more without moving on ends the walk.
func TestListDrafts_StopsWithoutProgress(t *testing.T) {
	page := `{"ok":true,"has_more":true,"drafts":[{"id":"Dr1","last_updated_ts":"3.0"}]}`
	c, ds := newDraftServer(t, map[string][]string{"drafts.list": {page}})
	got, err := c.ListDrafts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || len(ds.forms["drafts.list"]) != 2 {
		t.Errorf("got %d drafts over %d calls, want 1 over 2", len(got), len(ds.forms["drafts.list"]))
	}
}

func TestDraftCalls_RefusalIsDraftRejectedError(t *testing.T) {
	c, _ := newDraftServer(t, map[string][]string{
		"drafts.create": {`{"ok":false,"error":"attached_draft_exists"}`},
		"drafts.update": {`{"ok":false,"error":"draft_has_conflict"}`},
		"drafts.delete": {`{"ok":false,"error":"draft_delete_invalid"}`},
	})
	ctx := context.Background()
	w := DraftWrite{ChannelID: "C1", Text: "x"}
	if _, err := c.CreateDraft(ctx, w); DraftRejectionCode(err) != "attached_draft_exists" {
		t.Errorf("create err = %v", err)
	}
	if _, err := c.UpdateDraft(ctx, "Dr1", w); DraftRejectionCode(err) != "draft_has_conflict" {
		t.Errorf("update err = %v", err)
	}
	if err := c.DeleteDraft(ctx, "Dr1"); DraftRejectionCode(err) != "draft_delete_invalid" {
		t.Errorf("delete err = %v", err)
	}
	if DraftRejectionCode(context.Canceled) != "" {
		t.Error("a transport error is not a rejection")
	}
}

func TestScheduleDraftCreatesNativeScheduledMessage(t *testing.T) {
	const at = 1893528245
	for _, tt := range []struct {
		name, parent, destinations string
		broadcast                  bool
	}{
		{"channel", "", `[{"channel_id":"C1"}]`, false},
		{"reply", "10.5", `[{"channel_id":"C1","thread_ts":"10.5","broadcast":false}]`, false},
		{"broadcast reply", "10.5", `[{"channel_id":"C1","thread_ts":"10.5","broadcast":true}]`, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, srv := newDraftServer(t, map[string][]string{"drafts.create": {
				`{"ok":true,"draft":{"id":"Dr1","is_from_composer":true,"date_scheduled":1893528245,"destinations":` + tt.destinations + `}}`,
			}})
			d, err := c.ScheduleDraft(context.Background(), DraftWrite{ChannelID: "C1", ThreadTS: tt.parent, Text: "hello"}, time.Unix(at, 0), tt.broadcast)
			if err != nil || d.ID != "Dr1" || d.DateScheduled != at || d.Writable() {
				t.Fatalf("schedule returned %+v, %v", d, err)
			}
			forms := srv.forms["drafts.create"]
			if len(forms) != 1 || len(srv.forms) != 1 {
				t.Fatalf("calls = %v, want exactly one drafts.create", srv.forms)
			}
			f := forms[0]
			if f.Get("destinations") != tt.destinations || f.Get("is_from_composer") != "true" || f.Get("date_scheduled") != "1893528245" ||
				f.Get("attachments") != "[]" || f.Get("file_ids") != "[]" || !uuidRe.MatchString(f.Get("client_msg_id")) ||
				!strings.Contains(f.Get("blocks"), `"text":"hello"`) || f.Has("draft_id") {
				t.Errorf("schedule form = %v", f)
			}
		})
	}
}

func TestScheduleDraftNeedsConfirmedMatchingResponse(t *testing.T) {
	for _, tt := range []struct {
		name, body, refusal string
	}{
		{"Slack refusal", `{"ok":false,"error":"time_too_far"}`, "time_too_far"},
		{"missing ok", `{"error":"time_too_far","draft":{"id":"Dr1","date_scheduled":1893528245,"destinations":[{"channel_id":"C1"}]}}`, ""},
		{"wrong second", `{"ok":true,"draft":{"id":"Dr1","date_scheduled":1893528246,"destinations":[{"channel_id":"C1"}]}}`, ""},
		{"wrong channel", `{"ok":true,"draft":{"id":"Dr1","date_scheduled":1893528245,"destinations":[{"channel_id":"C2"}]}}`, ""},
		{"wrong thread", `{"ok":true,"draft":{"id":"Dr1","date_scheduled":1893528245,"destinations":[{"channel_id":"C1","thread_ts":"10.5"}]}}`, ""},
		{"wrong broadcast", `{"ok":true,"draft":{"id":"Dr1","date_scheduled":1893528245,"destinations":[{"channel_id":"C1","broadcast":true}]}}`, ""},
		{"multiple destinations", `{"ok":true,"draft":{"id":"Dr1","date_scheduled":1893528245,"destinations":[{"channel_id":"C1"},{"channel_id":"C2"}]}}`, ""},
		{"no ID", `{"ok":true,"draft":{"date_scheduled":1893528245,"destinations":[{"channel_id":"C1"}]}}`, ""},
		{"sent", `{"ok":true,"draft":{"id":"Dr1","is_sent":true,"date_scheduled":1893528245,"destinations":[{"channel_id":"C1"}]}}`, ""},
		{"deleted", `{"ok":true,"draft":{"id":"Dr1","is_deleted":true,"date_scheduled":1893528245,"destinations":[{"channel_id":"C1"}]}}`, ""},
		{"malformed response", `not JSON`, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, srv := newDraftServer(t, map[string][]string{"drafts.create": {tt.body}})
			d, err := c.ScheduleDraft(context.Background(), DraftWrite{ChannelID: "C1", Text: "hello"}, time.Unix(1893528245, 0), false)
			if err == nil || d.ID != "" || DraftRejectionCode(err) != tt.refusal {
				t.Fatalf("schedule = %+v, %v; want rejection code %q", d, err, tt.refusal)
			}
			if len(srv.forms["drafts.create"]) != 1 || len(srv.forms) != 1 {
				t.Errorf("failed schedule repeated or used another endpoint: %v", srv.forms)
			}
		})
	}
}

func TestScheduleDraftRefusesMissingDestinationOrBlankText(t *testing.T) {
	c, srv := newDraftServer(t, nil)
	for _, write := range []DraftWrite{{Text: "hello"}, {ChannelID: "C1", Text: " \n\t"}} {
		if _, err := c.ScheduleDraft(context.Background(), write, time.Unix(1893528245, 0), false); err == nil {
			t.Errorf("scheduled invalid draft: %+v", write)
		}
	}
	if len(srv.forms) != 0 {
		t.Errorf("invalid drafts made requests: %v", srv.forms)
	}
}

func TestUpdateDraft_ReturnsTheStoredDraft(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "drafts_update_autosave.json"))
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Response json.RawMessage `json:"response"`
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	cl, _ := newDraftServer(t, map[string][]string{"drafts.update": {string(c.Response)}})
	d, err := cl.UpdateDraft(context.Background(), "Dr0EXAMPLE01", DraftWrite{ChannelID: "C0EXAMPLE01", Text: "draft text 1"})
	if err != nil {
		t.Fatal(err)
	}
	if d.ID != "Dr0EXAMPLE01" || d.LastUpdatedTS != "1795617850.177844" {
		t.Errorf("draft = %+v", d)
	}
}

// drafts.delete is not captured: draft_id and client_last_updated_ts
// (now, unix ms) follow the clients that call it against live
// workspaces (see the spec's Evidence).
func TestDeleteDraft_Form(t *testing.T) {
	c, ds := newDraftServer(t, map[string][]string{"drafts.delete": {`{"ok":true}`}})
	before := time.Now().UnixMilli()
	if err := c.DeleteDraft(context.Background(), "Dr1"); err != nil {
		t.Fatal(err)
	}
	f := ds.forms["drafts.delete"][0]
	if f.Get("draft_id") != "Dr1" {
		t.Errorf("draft_id = %q", f.Get("draft_id"))
	}
	if ms, err := parseMillis(f.Get("client_last_updated_ts")); err != nil || ms < before {
		t.Errorf("client_last_updated_ts = %q, want now in unix ms", f.Get("client_last_updated_ts"))
	}
}

// chat.postMessage's draft fields are documented by Slack but not
// captured from the web client.
func TestSendDraft_PostsDraftFields(t *testing.T) {
	c, ds := newDraftServer(t, map[string][]string{"chat.postMessage": {`{"ok":true,"ts":"5.0"}`}})
	ts, mr, err := c.SendDraft(context.Background(), "C1", "10.0", "hi *there*", true,
		DraftRef{ID: "Dr1", LastUpdatedTS: "1795617850.177844"})
	if err != nil {
		t.Fatal(err)
	}
	if ts != "5.0" || mr != "hi *there*" {
		t.Errorf("ts, mrkdwn = %q, %q", ts, mr)
	}
	f := ds.forms["chat.postMessage"][0]
	for k, want := range map[string]string{
		"draft_id":                      "Dr1",
		"current_draft_last_updated_ts": "1795617850.177844",
		"channel":                       "C1",
		"thread_ts":                     "10.0",
		"reply_broadcast":               "true",
		"text":                          "hi *there*",
	} {
		if f.Get(k) != want {
			t.Errorf("%s = %q, want %q", k, f.Get(k), want)
		}
	}
	if !uuidRe.MatchString(f.Get("client_msg_id")) || f.Get("blocks") == "" {
		t.Errorf("client_msg_id = %q, blocks = %q", f.Get("client_msg_id"), f.Get("blocks"))
	}
}

func TestSendDraft_RefusalIsSlackErrorResponse(t *testing.T) {
	c, _ := newDraftServer(t, map[string][]string{"chat.postMessage": {`{"ok":false,"error":"draft_already_sent"}`}})
	_, _, err := c.SendDraft(context.Background(), "C1", "", "hi", false, DraftRef{ID: "Dr1"})
	var r slack.SlackErrorResponse
	if !errors.As(err, &r) || r.Err != "draft_already_sent" {
		t.Errorf("err = %v, want SlackErrorResponse draft_already_sent", err)
	}
}
