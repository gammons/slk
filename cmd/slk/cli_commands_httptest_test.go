package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gammons/slk/internal/slack/edge"
)

// TestCLICommandsEndToEndHTTP drives the real *slackclient.Client and
// *edge.Client through BrowserTransport against an httptest.NewTLSServer
// via newTestClient (reusing the test helper in bootstrap_adapters_test.go).
func TestCLICommandsEndToEndHTTP(t *testing.T) {
	var (
		mu                 sync.Mutex
		methodsCalled      []string
		uploadedBodies     []string
		lastPostForm       map[string]string
		lastUpdateForm     map[string]string
		lastDeleteForm     map[string]string
		lastMarkForm       map[string]string
		lastThreadMarkForm map[string]string
		lastReactForm      map[string]string
		lastUnreactForm    map[string]string
		lastCompleteForm   map[string]string
		lastSearchForm     map[string]string
	)
	record := func(name string) {
		mu.Lock()
		defer mu.Unlock()
		methodsCalled = append(methodsCalled, name)
	}
	copyForm := func(r *http.Request) map[string]string {
		_ = r.ParseForm()
		m := make(map[string]string, len(r.Form))
		for k, vals := range r.Form {
			if len(vals) > 0 {
				m[k] = vals[0]
			}
		}
		return m
	}

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/upload":
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			uploadedBodies = append(uploadedBodies, string(body))
			mu.Unlock()
			record("upload")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
			return

		case strings.HasPrefix(r.URL.Path, "/cache/T_TEST/users/search"):
			record("edge:users/search")
			_, _ = w.Write([]byte(`{
				"ok": true,
				"results": [
					{"id": "U_EXT", "name": "paul", "team_id": "T_OTHER", "profile": {"real_name": "Paul Koonar"}},
					{"id": "U_DEL", "name": "gone", "team_id": "T_TEST", "deleted": true, "profile": {"real_name": "Gone"}}
				]
			}`))
			return
		}

		method := strings.TrimPrefix(r.URL.Path, "/api/")
		record(method)
		formMap := copyForm(r)

		switch method {
		case "auth.test":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":      true,
				"url":     "https://acme.slack.com/",
				"team":    "Acme",
				"user":    "pauli",
				"team_id": "T_TEST",
				"user_id": "U_ME",
			})
		case "conversations.open":
			_, _ = w.Write([]byte(`{"ok": true, "channel": {"id": "D_OPENED"}, "already_open": true}`))
		case "chat.postMessage":
			mu.Lock()
			lastPostForm = formMap
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ok": true, "channel": "C_REAL", "ts": "1712345678.000111"}`))
		case "chat.getPermalink":
			_, _ = w.Write([]byte(`{"ok": true, "permalink": "https://acme.slack.com/archives/C_REAL/p1712345678000111"}`))
		case "chat.update":
			mu.Lock()
			lastUpdateForm = formMap
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ok": true, "channel": "C_REAL", "ts": "1712345678.000111", "text": "edited body"}`))
		case "chat.delete":
			mu.Lock()
			lastDeleteForm = formMap
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ok": true, "channel": "C_REAL", "ts": "1712345678.000111"}`))
		case "reactions.add":
			mu.Lock()
			lastReactForm = formMap
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ok": true}`))
		case "reactions.remove":
			mu.Lock()
			lastUnreactForm = formMap
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ok": true}`))
		case "files.getUploadURLExternal":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":         true,
				"upload_url": "https://files.slack.com/upload",
				"file_id":    "F_" + formMap["filename"],
			})
		case "files.completeUploadExternal":
			mu.Lock()
			lastCompleteForm = formMap
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ok": true, "files": [{"id": "F_a.txt", "title": "a.txt"}, {"id": "F_b.txt", "title": "b.txt"}]}`))
		case "client.counts":
			_, _ = w.Write([]byte(`{
				"ok": true,
				"channels": [
					{"id": "C_UNREAD", "has_unreads": true, "mention_count": 2},
					{"id": "C_READ", "has_unreads": false, "mention_count": 0}
				],
				"ims": [
					{"id": "D_UNREAD", "has_unreads": true, "mention_count": 1}
				],
				"threads": {"has_unreads": true, "unread_count": 1, "mention_count": 1}
			}`))
		case "users.conversations":
			_, _ = w.Write([]byte(`{
				"ok": true,
				"channels": [
					{"id": "C_UNREAD", "name": "devteam", "is_private": true},
					{"id": "C_READ", "name": "random", "is_private": false},
					{"id": "D_UNREAD", "is_im": true, "user": "U_ALICE"}
				]
			}`))
		case "conversations.history":
			_, _ = w.Write([]byte(`{
				"ok": true,
				"messages": [
					{"ts": "1712345678.900000", "user": "U_ALICE", "text": "latest msg"}
				]
			}`))
		case "conversations.replies":
			_, _ = w.Write([]byte(`{
				"ok": true,
				"messages": [
					{"ts": "1712345678.100000", "user": "U_ALICE", "text": "parent"},
					{"ts": "1712345678.200000", "user": "U_BOB", "text": "reply 1"},
					{"ts": "1712345678.300000", "user": "U_ME", "text": "reply 2"}
				]
			}`))
		case "conversations.mark":
			mu.Lock()
			lastMarkForm = formMap
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ok": true}`))
		case "subscriptions.thread.mark":
			mu.Lock()
			lastThreadMarkForm = formMap
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ok": true}`))
		case "search.messages":
			mu.Lock()
			lastSearchForm = formMap
			if r.URL.Query().Get("query") != "" {
				lastSearchForm["query"] = r.URL.Query().Get("query")
			}
			mu.Unlock()
			_, _ = w.Write([]byte(`{
				"ok": true,
				"messages": {
					"total": 1,
					"matches": [
						{"ts": "1712345678.555555", "username": "alice", "text": "deploy done", "channel": {"id": "C_UNREAD", "name": "devteam"}}
					]
				}
			}`))
		default:
			t.Errorf("unexpected Slack API call: %s", r.URL.Path)
			_, _ = w.Write([]byte(`{"ok": false, "error": "unknown_method"}`))
		}
	}))
	defer srv.Close()

	realClient := newTestClient(t, srv)
	if err := realClient.Connect(context.Background()); err != nil {
		t.Fatalf("Connect against httptest: %v", err)
	}
	realEdge := edge.New("xoxc-test", realClient.TeamID(), realClient.HTTPClient())

	run := func(group string, args ...string) (string, string, error) {
		var stdout, stderr bytes.Buffer
		env := cliEnv{
			stdin:  strings.NewReader(""),
			stdout: &stdout,
			stderr: &stderr,
			open: func(_ context.Context, _ string) (cliClient, userSearcher, error) {
				return realClient, realEdge, nil
			},
		}
		err := dispatchCLICommand(context.Background(), env, group, args)
		return stdout.String(), stderr.String(), err
	}

	t.Run("workspace whoami", func(t *testing.T) {
		out, _, err := run("workspace", "whoami", "--json")
		if err != nil {
			t.Fatalf("whoami: %v", err)
		}
		var got map[string]any
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatal(err)
		}
		if got["team_id"] != "T_TEST" || got["user_id"] != "U_ME" || got["user_name"] != "pauli" {
			t.Fatalf("unexpected whoami: %#v", got)
		}
	})

	t.Run("messages send auto-opens DM for U and W IDs and returns real ts", func(t *testing.T) {
		for _, uid := range []string{"U_ALICE", "W_GRID1"} {
			out, _, err := run("messages", "send", "--recipient-id", uid, "--message", "hello real", "--json")
			if err != nil {
				t.Fatalf("send to %s: %v", uid, err)
			}
			var got map[string]any
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatal(err)
			}
			if got["channel"] != "D_OPENED" || got["ts"] != "1712345678.000111" || !strings.Contains(got["permalink"].(string), "p1712345678000111") {
				t.Fatalf("unexpected send json for %s: %#v", uid, got)
			}
			mu.Lock()
			postedChannel := lastPostForm["channel"]
			mu.Unlock()
			if postedChannel != "D_OPENED" {
				t.Fatalf("expected chat.postMessage to D_OPENED for %s, got %q", uid, postedChannel)
			}
		}
	})

	t.Run("messages send multi-file upload", func(t *testing.T) {
		dir := t.TempDir()
		f1 := filepath.Join(dir, "a.txt")
		f2 := filepath.Join(dir, "b.txt")
		_ = os.WriteFile(f1, []byte("file-one"), 0o600)
		_ = os.WriteFile(f2, []byte("file-two"), 0o600)

		out, _, err := run("messages", "send", "--recipient-id", "C_UNREAD", "--file", f1, "--file", f2, "--message", "docs", "--json")
		if err != nil {
			t.Fatalf("upload: %v", err)
		}
		var got map[string]any
		if err := json.Unmarshal([]byte(out), &got); err != nil || got["files"] != float64(2) {
			t.Fatalf("unexpected upload json: %s (%v)", out, err)
		}
		mu.Lock()
		bodies := slices.Clone(uploadedBodies)
		complete := lastCompleteForm
		mu.Unlock()
		if len(bodies) != 2 || !strings.Contains(bodies[0], "file-one") || !strings.Contains(bodies[1], "file-two") {
			t.Fatalf("unexpected uploaded file bodies: %#v", bodies)
		}
		if complete["channel_id"] != "C_UNREAD" || complete["initial_comment"] != "docs" ||
			!strings.Contains(complete["files"], "F_a.txt") || !strings.Contains(complete["files"], "F_b.txt") {
			t.Fatalf("unexpected files.completeUploadExternal payload: %#v", complete)
		}
	})

	t.Run("messages edit returns original ts not mrkdwn body", func(t *testing.T) {
		out, _, err := run("messages", "edit", "--channel-id", "C_REAL", "--timestamp", "1712345678.000111", "--message", "edited body", "--json")
		if err != nil {
			t.Fatalf("edit: %v", err)
		}
		var got map[string]any
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatal(err)
		}
		if got["ts"] != "1712345678.000111" {
			t.Fatalf("expected ts 1712345678.000111 (not message text), got %#v", got)
		}
		mu.Lock()
		updTS := lastUpdateForm["ts"]
		mu.Unlock()
		if updTS != "1712345678.000111" {
			t.Fatalf("expected chat.update ts, got %q", updTS)
		}
	})

	t.Run("messages react, unreact, and delete", func(t *testing.T) {
		if _, _, err := run("messages", "react", "--channel-id", "C_REAL", "--timestamp", "1712345678.000111", "--emoji", ":thumbsup:", "--json"); err != nil {
			t.Fatalf("react: %v", err)
		}
		if _, _, err := run("messages", "unreact", "--channel-id", "C_REAL", "--timestamp", "1712345678.000111", "--emoji", ":thumbsup:", "--json"); err != nil {
			t.Fatalf("unreact: %v", err)
		}
		if _, _, err := run("messages", "delete", "--channel-id", "C_REAL", "--timestamp", "1712345678.000111", "--json"); err != nil {
			t.Fatalf("delete: %v", err)
		}
		mu.Lock()
		rf, uf, df := lastReactForm, lastUnreactForm, lastDeleteForm
		mu.Unlock()
		if rf["name"] != "thumbsup" || rf["channel"] != "C_REAL" || rf["timestamp"] != "1712345678.000111" {
			t.Fatalf("unexpected reactions.add form: %#v", rf)
		}
		if uf["name"] != "thumbsup" || uf["channel"] != "C_REAL" || uf["timestamp"] != "1712345678.000111" {
			t.Fatalf("unexpected reactions.remove form: %#v", uf)
		}
		if df["channel"] != "C_REAL" || df["ts"] != "1712345678.000111" {
			t.Fatalf("unexpected chat.delete form: %#v", df)
		}
	})

	t.Run("conversations unread filters out read channels", func(t *testing.T) {
		out, _, err := run("conversations", "unread", "--json")
		if err != nil {
			t.Fatalf("unread: %v", err)
		}
		var got struct {
			UnreadChannels []cliUnreadChannel `json:"unread_channels"`
			Threads        cliUnreadThreads   `json:"threads"`
		}
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatal(err)
		}
		if len(got.UnreadChannels) != 2 {
			t.Fatalf("expected 2 unread rows (excluding C_READ), got %+v", got.UnreadChannels)
		}
		if got.UnreadChannels[0].ID != "C_UNREAD" || got.UnreadChannels[0].Name != "devteam" {
			t.Fatalf("unexpected unread[0]: %+v", got.UnreadChannels[0])
		}
		if got.UnreadChannels[1].ID != "D_UNREAD" || got.UnreadChannels[1].User != "U_ALICE" {
			t.Fatalf("unexpected unread[1]: %+v", got.UnreadChannels[1])
		}
		if !got.Threads.HasUnreads || got.Threads.MentionCount != 1 {
			t.Fatalf("unexpected threads: %+v", got.Threads)
		}
	})

	t.Run("conversations read thread limit and mark-read", func(t *testing.T) {
		out, _, err := run("conversations", "read", "C_UNREAD", "--thread-ts", "1712345678.100000", "--limit", "2", "--json")
		if err != nil {
			t.Fatalf("read thread: %v", err)
		}
		var got struct {
			Messages []struct {
				Text string `json:"text"`
			} `json:"messages"`
		}
		if err := json.Unmarshal([]byte(out), &got); err != nil || len(got.Messages) != 2 {
			t.Fatalf("expected 2 truncated thread messages, got %s (%v)", out, err)
		}
		if got.Messages[0].Text != "reply 1" || got.Messages[1].Text != "reply 2" {
			t.Fatalf("expected last 2 replies [reply 1, reply 2], got %+v", got.Messages)
		}

		if _, _, err := run("conversations", "mark-read", "C_UNREAD", "--json"); err != nil {
			t.Fatalf("mark-read: %v", err)
		}
		if _, _, err := run("conversations", "mark-read", "C_UNREAD", "--thread-ts", "1712345678.100000", "--json"); err != nil {
			t.Fatalf("mark-read thread: %v", err)
		}
		mu.Lock()
		markedTS := lastMarkForm["ts"]
		threadMark := lastThreadMarkForm
		mu.Unlock()
		if markedTS != "1712345678.900000" {
			t.Fatalf("expected mark-read to use latest history ts, got %q", markedTS)
		}
		if threadMark["channel"] != "C_UNREAD" || threadMark["thread_ts"] != "1712345678.100000" || threadMark["ts"] != "1712345678.300000" || threadMark["read"] != "1" {
			t.Fatalf("unexpected subscriptions.thread.mark form: %#v", threadMark)
		}
	})

	t.Run("search people via real edge client and search messages", func(t *testing.T) {
		out, _, err := run("search", "people", "paul", "--json")
		if err != nil {
			t.Fatalf("search people: %v", err)
		}
		var people struct {
			People []cliPerson `json:"people"`
		}
		if err := json.Unmarshal([]byte(out), &people); err != nil {
			t.Fatal(err)
		}
		if len(people.People) != 1 || people.People[0].ID != "U_EXT" || !people.People[0].IsExternal {
			t.Fatalf("unexpected people: %+v", people.People)
		}

		out, _, err = run("search", "messages", "-staging", "deploy", "--json")
		if err != nil {
			t.Fatalf("search messages: %v", err)
		}
		if !strings.Contains(out, `"deploy done"`) {
			t.Fatalf("unexpected search messages json: %s", out)
		}
		mu.Lock()
		sq := lastSearchForm["query"]
		mu.Unlock()
		if sq != "-staging deploy" {
			t.Fatalf("expected search.messages wire query %q, got %q", "-staging deploy", sq)
		}
	})

	mu.Lock()
	called := slices.Clone(methodsCalled)
	mu.Unlock()
	for _, want := range []string{
		"auth.test",
		"conversations.open",
		"chat.postMessage",
		"chat.getPermalink",
		"files.getUploadURLExternal",
		"upload",
		"files.completeUploadExternal",
		"chat.update",
		"reactions.add",
		"reactions.remove",
		"chat.delete",
		"client.counts",
		"users.conversations",
		"conversations.history",
		"conversations.replies",
		"conversations.mark",
		"subscriptions.thread.mark",
		"edge:users/search",
		"search.messages",
	} {
		if !slices.Contains(called, want) {
			t.Errorf("expected HTTP endpoint %q to be called; got %v", want, called)
		}
	}
}

func TestCLICommandsEnterpriseGridHTTP(t *testing.T) {
	// Grid org session: users.conversations rejected -> client.userBoot fallback.
	orgSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch strings.TrimPrefix(r.URL.Path, "/api/") {
		case "auth.test":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":            true,
				"url":           "https://grid.enterprise.slack.com/",
				"team":          "Grid Org",
				"user":          "pauli",
				"team_id":       "E_GRID",
				"enterprise_id": "E_GRID",
				"user_id":       "U_ME",
			})
		case "users.conversations":
			_, _ = w.Write([]byte(`{"ok": false, "error": "enterprise_is_restricted"}`))
		case "client.userBoot":
			_, _ = w.Write([]byte(`{
				"ok": true,
				"channels": [
					{"id": "C_ORG", "name": "org-all", "is_channel": true, "is_private": true}
				],
				"ims": [
					{"id": "D_DEACT", "user": "U_DEACT", "is_im": true, "is_open": true, "context_team_id": "T_MEM"}
				],
				"is_open": ["C_ORG", "D_DEACT"]
			}`))
		case "client.counts":
			_, _ = w.Write([]byte(`{
				"ok": true,
				"channels": [
					{"id": "C_ORG", "has_unreads": true, "mention_count": 1},
					{"id": "C_MEM", "has_unreads": true, "mention_count": 2},
					{"id": "C_OTHER", "has_unreads": true, "mention_count": 3}
				],
				"ims": [
					{"id": "D_DEACT", "has_unreads": true, "mention_count": 0},
					{"id": "D_INFO", "has_unreads": true, "mention_count": 1}
				],
				"threads": {"has_unreads": true, "unread_count": 1, "mention_count": 1}
			}`))
		default:
			t.Errorf("unexpected org endpoint: %s", r.URL.Path)
			_, _ = w.Write([]byte(`{"ok": false, "error": "unknown_method"}`))
		}
	}))
	defer orgSrv.Close()

	memSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch strings.TrimPrefix(r.URL.Path, "/api/") {
		case "auth.test":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":            true,
				"url":           "https://team.enterprise.slack.com/",
				"team":          "Member Team",
				"user":          "pauli",
				"team_id":       "T_MEM",
				"enterprise_id": "E_GRID",
				"user_id":       "U_ME",
			})
		case "users.conversations":
			_, _ = w.Write([]byte(`{
				"ok": true,
				"channels": [
					{"id": "C_MEM", "name": "team-room", "is_private": false}
				]
			}`))
		case "conversations.info":
			_ = r.ParseForm()
			if r.FormValue("channel") == "D_INFO" {
				_, _ = w.Write([]byte(`{
					"ok": true,
					"channel": {"id": "D_INFO", "is_im": true, "user": "U_INFO"}
				}`))
				return
			}
			_, _ = w.Write([]byte(`{"ok": false, "error": "channel_not_found"}`))
		default:
			t.Errorf("unexpected member endpoint: %s", r.URL.Path)
			_, _ = w.Write([]byte(`{"ok": false, "error": "unknown_method"}`))
		}
	}))
	defer memSrv.Close()

	orgClient := newTestClient(t, orgSrv)
	if err := orgClient.Connect(context.Background()); err != nil {
		t.Fatalf("org connect: %v", err)
	}
	memClient := newTestClient(t, memSrv)
	if err := memClient.Connect(context.Background()); err != nil {
		t.Fatalf("member connect: %v", err)
	}

	var stdout, stderr bytes.Buffer
	orgEnv := cliEnv{
		stdin:  strings.NewReader(""),
		stdout: &stdout,
		stderr: &stderr,
		open: func(_ context.Context, _ string) (cliClient, userSearcher, error) {
			return orgClient, nil, nil
		},
	}
	if err := dispatchCLICommand(context.Background(), orgEnv, "conversations", []string{"list", "--json"}); err != nil {
		t.Fatalf("org list: %v", err)
	}
	if !strings.Contains(stdout.String(), `"org-all"`) {
		t.Fatalf("expected userBoot fallback channel org-all, got %s", stdout.String())
	}

	stdout.Reset()
	if err := dispatchCLICommand(context.Background(), orgEnv, "conversations", []string{"unread", "--json"}); err != nil {
		t.Fatalf("org unread: %v", err)
	}
	if !strings.Contains(stdout.String(), `"org-all"`) || !strings.Contains(stdout.String(), `"is_private": true`) {
		t.Fatalf("expected org-all with is_private=true, got %s", stdout.String())
	}

	// Member session delegates client.counts to org sibling and filters to C_MEM.
	stdout.Reset()
	memEnv := cliEnv{
		stdin:  strings.NewReader(""),
		stdout: &stdout,
		stderr: &stderr,
		open: func(_ context.Context, _ string) (cliClient, userSearcher, error) {
			return memClient, nil, nil
		},
		openGridOrg: func(_ context.Context, entID, uid string) (cliClient, error) {
			if entID != "E_GRID" || uid != "U_ME" {
				t.Fatalf("unexpected org sibling lookup: ent=%q uid=%q", entID, uid)
			}
			return orgClient, nil
		},
	}
	if err := dispatchCLICommand(context.Background(), memEnv, "conversations", []string{"unread", "--json"}); err != nil {
		t.Fatalf("member unread: %v", err)
	}
	var got struct {
		UnreadChannels []cliUnreadChannel `json:"unread_channels"`
		Threads        cliUnreadThreads   `json:"threads"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.UnreadChannels) != 3 || got.UnreadChannels[0].ID != "C_MEM" || got.UnreadChannels[0].Name != "team-room" {
		t.Fatalf("expected [C_MEM, D_DEACT, D_INFO], got %+v", got.UnreadChannels)
	}
	if got.UnreadChannels[0].IsPrivate == nil || *got.UnreadChannels[0].IsPrivate {
		t.Fatalf("expected is_private=false for C_MEM, got %+v", got.UnreadChannels[0])
	}
	if got.UnreadChannels[1].ID != "D_DEACT" || got.UnreadChannels[1].User != "U_DEACT" {
		t.Fatalf("expected recovered D_DEACT/U_DEACT, got %+v", got.UnreadChannels[1])
	}
	if got.UnreadChannels[2].ID != "D_INFO" || got.UnreadChannels[2].User != "U_INFO" {
		t.Fatalf("expected recovered D_INFO/U_INFO, got %+v", got.UnreadChannels[2])
	}
}

func TestCLICommandsCancelReachesHTTP(t *testing.T) {
	started := make(chan struct{})
	stopServer := make(chan struct{})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch strings.TrimPrefix(r.URL.Path, "/api/") {
		case "auth.test":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":      true,
				"url":     "https://acme.slack.com/",
				"team":    "Acme",
				"user":    "pauli",
				"team_id": "T_TEST",
				"user_id": "U_ME",
			})
		case "client.counts":
			close(started)
			select {
			case <-r.Context().Done():
			case <-stopServer:
			}
		default:
			_, _ = w.Write([]byte(`{"ok": true}`))
		}
	}))
	defer srv.Close()
	defer close(stopServer)

	client := newTestClient(t, srv)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	attachCLIClientContext(client, ctx)
	if err := client.Connect(ctx); err != nil {
		t.Fatalf("connect: %v", err)
	}

	var stdout, stderr bytes.Buffer
	env := cliEnv{
		stdin:  strings.NewReader(""),
		stdout: &stdout,
		stderr: &stderr,
		open: func(_ context.Context, _ string) (cliClient, userSearcher, error) {
			return client, nil, nil
		},
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- dispatchCLICommand(ctx, env, "conversations", []string{"unread"})
	}()

	<-started
	time.Sleep(25 * time.Millisecond)
	start := time.Now()
	cancel()

	select {
	case err := <-errCh:
		if time.Since(start) > time.Second {
			t.Fatalf("HTTP cancel took too long: %v", time.Since(start))
		}
		if err == nil || (!strings.Contains(err.Error(), "context canceled") && err != context.Canceled) {
			t.Fatalf("expected context canceled error, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for cancelled client.counts HTTP request")
	}
}
