package slackclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gammons/slk/internal/core"
)

func loadActivityFixture(t *testing.T) ActivityFeedResult {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", "activity_feed.json"))
	if err != nil {
		t.Fatalf("reading fixture: %v", err)
	}
	res, err := parseActivityFeed(body)
	if err != nil {
		t.Fatalf("parseActivityFeed: %v", err)
	}
	return res
}

func TestParseActivityFeed_Counts(t *testing.T) {
	res := loadActivityFixture(t)

	if got, want := len(res.Items), 30; got != want {
		t.Fatalf("item count = %d, want %d", got, want)
	}
	if res.NextCursor == "" {
		t.Error("NextCursor is empty; want the fixture's next_cursor")
	}

	counts := map[string]int{}
	for _, it := range res.Items {
		counts[it.Type]++
	}
	want := map[string]int{
		"thread_v2":        5,
		"at_user":          6,
		"at_channel":       6,
		"dm":               4,
		"bot_dm_bundle":    2,
		"message_reaction": 6,
		"at_user_group":    1,
	}
	for typ, n := range want {
		if counts[typ] != n {
			t.Errorf("type %q count = %d, want %d", typ, counts[typ], n)
		}
	}
}

func TestParseActivityFeed_ChannelIDPresent(t *testing.T) {
	res := loadActivityFixture(t)
	for _, it := range res.Items {
		if it.ChannelID == "" {
			t.Errorf("item key=%q type=%q has empty ChannelID", it.Key, it.Type)
		}
		if it.Key == "" {
			t.Errorf("item type=%q has empty Key", it.Type)
		}
		if it.FeedTS == "" {
			t.Errorf("item key=%q has empty FeedTS", it.Key)
		}
	}
}

func TestParseActivityFeed_PerTypeExtraction(t *testing.T) {
	res := loadActivityFixture(t)

	var sawReaction, sawThread, sawMention, sawDM, sawBotDM bool
	for _, it := range res.Items {
		switch it.Type {
		case "message_reaction":
			sawReaction = true
			if it.Reaction == "" {
				t.Errorf("message_reaction key=%q has empty Reaction", it.Key)
			}
			if it.TS == "" {
				t.Errorf("message_reaction key=%q has empty TS", it.Key)
			}
		case "thread_v2":
			sawThread = true
			if it.ThreadTS == "" {
				t.Errorf("thread_v2 key=%q has empty ThreadTS", it.Key)
			}
			if it.TS == "" {
				t.Errorf("thread_v2 key=%q has empty TS (latest_ts)", it.Key)
			}
		case "at_user", "at_channel", "at_user_group":
			sawMention = true
			if it.AuthorID == "" {
				t.Errorf("mention key=%q has empty AuthorID", it.Key)
			}
			if it.TS == "" {
				t.Errorf("mention key=%q has empty TS", it.Key)
			}
		case "dm":
			sawDM = true
			if it.TS == "" {
				t.Errorf("dm key=%q has empty TS", it.Key)
			}
		case "bot_dm_bundle":
			sawBotDM = true
			if it.TS == "" {
				t.Errorf("bot_dm_bundle key=%q has empty TS", it.Key)
			}
			if !it.IsBot {
				t.Errorf("bot_dm_bundle key=%q expected IsBot=true", it.Key)
			}
		}
	}

	if !sawReaction {
		t.Error("no message_reaction item seen")
	}
	if !sawThread {
		t.Error("no thread_v2 item seen")
	}
	if !sawMention {
		t.Error("no mention item seen")
	}
	if !sawDM {
		t.Error("no dm item seen")
	}
	if !sawBotDM {
		t.Error("no bot_dm_bundle item seen")
	}
}

// A single malformed item (Slack internal endpoints occasionally return
// an unexpected JSON type for a field) must be skipped, not fail the
// whole page — the good items around it still parse.
func TestParseActivityFeed_SkipsMalformedItem(t *testing.T) {
	body := []byte(`{"ok":true,"items":[
		{"is_unread":true,"feed_ts":"1.1","key":"good-1","item":{"type":"at_user","message":{"channel":"C1","ts":"1.1","author_user_id":"U1"}}},
		{"is_unread":false,"feed_ts":"2.2","key":"bad","item":{"type":"at_user","message":false}},
		{"is_unread":true,"feed_ts":"3.3","key":"good-2","item":{"type":"dm","bundle_info":{"payload":{"dm_entry":{"latest_message":{"channel":"C2","ts":"3.3"}}}}}}
	],"response_metadata":{"next_cursor":"cur"}}`)

	res, err := parseActivityFeed(body)
	if err != nil {
		t.Fatalf("parseActivityFeed should not error on one malformed item: %v", err)
	}
	if got, want := len(res.Items), 2; got != want {
		t.Fatalf("expected 2 surviving items, got %d", got)
	}
	if res.Items[0].Key != "good-1" || res.Items[1].Key != "good-2" {
		t.Fatalf("surviving items in wrong order/identity: %q, %q", res.Items[0].Key, res.Items[1].Key)
	}
	if res.NextCursor != "cur" {
		t.Fatalf("next cursor lost: %q", res.NextCursor)
	}
}

// parseActivityMessages maps a messages.list response into a body map keyed
// by ActivityMsgKey, leniently: an empty-ts message is skipped, a malformed
// channel is skipped (not fatal), and ok:false is a wrapped error.
// A "channel" item carries its ref in the bundle payload's channel_entry,
// not in item.message. The committed capture has no "channel" item, so
// this body is hand-built to that shape.
func TestParseActivityFeed_ChannelItemReadsChannelEntry(t *testing.T) {
	body := []byte(`{"ok":true,"items":[
		{"is_unread":true,"feed_ts":"4.4","key":"channel-C3","item":{"type":"channel","bundle_info":{"payload":{"channel_entry":{"latest_message":{"channel":"C3","ts":"4.4"}}}}}}
	]}`)

	res, err := parseActivityFeed(body)
	if err != nil {
		t.Fatalf("parseActivityFeed: %v", err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(res.Items))
	}
	it := res.Items[0]
	if it.ChannelID != "C3" || it.TS != "4.4" {
		t.Fatalf("channel item ref = (%q, %q), want (\"C3\", \"4.4\")", it.ChannelID, it.TS)
	}
}

func TestParseActivityMessages_Fixture(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("testdata", "messages_list.json"))
	if err != nil {
		t.Fatalf("reading fixture: %v", err)
	}
	got, err := parseActivityMessages(body)
	if err != nil {
		t.Fatalf("parseActivityMessages: %v", err)
	}

	// 3 valid messages across 2 channels; empty-ts and malformed channel dropped.
	if len(got) != 3 {
		t.Fatalf("want 3 hydrated messages, got %d: %v", len(got), got)
	}
	m, ok := got[core.ActivityMsgKey("C0001TEST", "1700000001.000100")]
	if !ok || m.Text != "first hydrated body" || m.UserID != "U0001TEST" {
		t.Fatalf("C0001 first message wrong: %+v ok=%v", m, ok)
	}
	if _, ok := got[core.ActivityMsgKey("C0002TEST", "1700000003.000300")]; !ok {
		t.Fatalf("second channel message missing")
	}
	// The empty-ts message must not produce a key.
	if _, ok := got[core.ActivityMsgKey("C0001TEST", "")]; ok {
		t.Fatalf("empty-ts message should be skipped")
	}
	// The malformed channel must contribute nothing (and not error above).
	for k := range got {
		if len(k) >= 9 && k[:9] == "C0003TEST" {
			t.Fatalf("malformed channel should contribute no entries; got key %q", k)
		}
	}
}

func TestParseActivityMessages_NotOK(t *testing.T) {
	_, err := parseActivityMessages([]byte(`{"ok":false,"error":"invalid_arguments"}`))
	if err == nil {
		t.Fatal("ok:false should return an error")
	}
	if !strings.Contains(err.Error(), "invalid_arguments") {
		t.Fatalf("error should carry the Slack error: %v", err)
	}
}

func TestActivityMsgKey_NoCollision(t *testing.T) {
	// Distinct (channel, ts) pairs must not collide even when the raw
	// concatenations would ("C1"+"2.3" vs "C1"+"2.3" is fine, but the
	// separator prevents "C1","2.3" from matching "C","12.3").
	if core.ActivityMsgKey("C1", "2.3") == core.ActivityMsgKey("C", "12.3") {
		t.Fatal("ActivityMsgKey collision across a shifted channel/ts boundary")
	}
}

// The saved_reminder payload as captured live from activity.feed
// (2026-10-12). It names a saved item and its due time, and carries no
// message ref, so ChannelID and TS stay empty.
func TestParseActivityFeed_SavedReminder(t *testing.T) {
	body := []byte(`{"ok":true,"items":[{"feed_ts":"1791803337.000000","is_archived":false,"is_unread":true,"item":{"saved_reminder_payload":{"date_due":1791803337,"item_id":"Sa0C8D6B3E77","item_id_2":"0000000000.000000","item_id_3":"","item_type":"reminder"},"type":"saved_reminder"},"key":"saved_reminder.12285215116245.1.0","version":"a4a9800d"}]}`)

	res, err := parseActivityFeed(body)
	if err != nil {
		t.Fatalf("parseActivityFeed: %v", err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(res.Items))
	}
	want := core.ActivityItem{
		Key:      "saved_reminder.12285215116245.1.0",
		Type:     "saved_reminder",
		Subtype:  "reminder",
		IsUnread: true,
		FeedTS:   "1791803337.000000",
	}
	if got := res.Items[0]; got != want {
		t.Fatalf("reminder item =\n  %+v\nwant\n  %+v", got, want)
	}
}

func TestSetActivityRead_PostsEntries(t *testing.T) {
	for _, read := range []bool{true, false} {
		var gotPath, gotEntries string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			_ = r.ParseForm()
			gotEntries = r.PostForm.Get("entries")
			_, _ = w.Write([]byte(`{"ok":true}`))
		}))
		c := NewClient("xoxc-test", "d-cookie")
		pointClientAtTestServer(t, c, srv)

		err := c.SetActivityRead(context.Background(), "saved_reminder", "saved_reminder.1.1.0", "1791803337.000000", read)
		srv.Close()
		if err != nil {
			t.Fatalf("read=%v: SetActivityRead: %v", read, err)
		}
		wantPath := "/api/activity.markUnread"
		if read {
			wantPath = "/api/activity.markRead"
		}
		if gotPath != wantPath {
			t.Errorf("read=%v: path = %q, want %q", read, gotPath, wantPath)
		}
		wantEntries := `[{"type":"saved_reminder","key":"saved_reminder.1.1.0","feed_ts":"1791803337.000000"}]`
		if gotEntries != wantEntries {
			t.Errorf("read=%v: entries = %s, want %s", read, gotEntries, wantEntries)
		}
	}
}

func TestSetActivityRead_NotOKIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":false,"error":"invalid_arguments"}`))
	}))
	defer srv.Close()
	c := NewClient("xoxc-test", "d-cookie")
	pointClientAtTestServer(t, c, srv)

	err := c.SetActivityRead(context.Background(), "at_user", "k", "1.1", true)
	if err == nil || !strings.Contains(err.Error(), "invalid_arguments") {
		t.Fatalf("err = %v, want one carrying Slack's invalid_arguments", err)
	}
}

// Unlike activity.markRead, activity.archive takes one item as plain form
// fields, and calls its feed_ts "ts".
func TestClearActivity_PostsTheItem(t *testing.T) {
	var gotPath string
	var got [3]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_ = r.ParseForm()
		got = [3]string{r.PostForm.Get("type"), r.PostForm.Get("key"), r.PostForm.Get("ts")}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	c := NewClient("xoxc-test", "d-cookie")
	pointClientAtTestServer(t, c, srv)

	if err := c.ClearActivity(context.Background(), "at_user", "at_user-C1-1.1", "1.2"); err != nil {
		t.Fatalf("ClearActivity: %v", err)
	}

	if gotPath != "/api/activity.archive" {
		t.Errorf("path = %q, want /api/activity.archive", gotPath)
	}
	if want := [3]string{"at_user", "at_user-C1-1.1", "1.2"}; got != want {
		t.Errorf("type, key, ts = %q, want %q", got, want)
	}
}

func TestClearActivity_NotOKIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":false,"error":"invalid_arguments"}`))
	}))
	defer srv.Close()
	c := NewClient("xoxc-test", "d-cookie")
	pointClientAtTestServer(t, c, srv)

	err := c.ClearActivity(context.Background(), "at_user", "k", "1.1")
	if err == nil || !strings.Contains(err.Error(), "invalid_arguments") {
		t.Fatalf("err = %v, want one carrying Slack's invalid_arguments", err)
	}
}
