package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/ui"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/sidebar"
)

func TestTodoServiceUsesOriginatingWorkspace(t *testing.T) {
	const ts = "1700000001.000100"
	started, release := make(chan struct{}), make(chan struct{})
	var requests atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path == "/api/saved.list" {
			close(started)
			<-release
			fmt.Fprint(w, `{"ok":true,"saved_items":[]}`)
			return
		}
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		if method := strings.TrimPrefix(r.URL.Path, "/api/"); method != "saved.add" && method != "saved.update" && method != "saved.delete" {
			t.Errorf("unexpected request: %s", method)
		}
		if r.Form.Get("item_id") != "C1" || r.Form.Get("ts") != ts {
			t.Error("write did not preserve the original message ref")
		}
		fmt.Fprint(w, `{"ok":true}`)
	}))
	t.Cleanup(srv.Close)
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("request leaked to active workspace: %s", r.URL.Path)
		http.Error(w, "wrong workspace", http.StatusBadRequest)
	}))
	t.Cleanup(other.Close)

	router := newWorkspaceRouter()
	origin := &WorkspaceContext{TeamID: "TA", Client: newTestClient(t, srv)}
	active := &WorkspaceContext{TeamID: "TB", Client: newTestClient(t, other)}
	router.Add(origin)
	router.Add(active)
	router.Add(&WorkspaceContext{TeamID: "TC"})
	router.Set(origin)
	svc := todoService(router)
	ref := core.TodoRef{ChannelID: "C1", MessageTS: ts}
	done := make(chan error, 1)
	go func() { _, err := svc.List("TA"); done <- err }()
	select {
	case <-started:
	case err := <-done:
		close(release)
		t.Fatalf("list did not reach originating workspace: %v", err)
	}
	router.Set(active)
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for _, call := range []func(string, core.TodoRef) error{svc.Add, svc.Complete, svc.Cancel} {
		if err := call("TA", ref); err != nil {
			t.Fatal(err)
		}
		for _, team := range []string{"missing", "TC"} {
			if err := call(team, ref); err == nil {
				t.Fatalf("write succeeded for unavailable workspace %s", team)
			}
		}
	}
	if got := requests.Load(); got != 4 {
		t.Errorf("originating workspace got %d calls, want 4", got)
	}
}

func TestTodoPromptPersistsCompleteAndRemoveOnSlack(t *testing.T) {
	const parentTS = "1700000001.000100"
	const replyTS = "1700000002.000200"
	var mu sync.Mutex
	states := make(map[string]string)
	var added []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		switch r.URL.Path {
		case "/api/saved.list":
			ts, next := parentTS, ""
			if r.Form.Get("cursor") == "reply-page" {
				ts = replyTS
			} else if states[replyTS] != "" {
				next = "reply-page"
			}
			row := ""
			if state := states[ts]; state != "" {
				row = fmt.Sprintf(`{"item_type":"message","item_id":"C1","ts":%q,"todo_state":%q}`, ts, state)
			}
			fmt.Fprintf(w, `{"ok":true,"saved_items":[%s],"response_metadata":{"next_cursor":%q}}`, row, next)
			return
		case "/api/messages.list":
			fmt.Fprintf(w, `{"ok":true,"messages_data":{"C1":{"messages":[{"ts":%q,"text":"Channel preview from Slack","user":"U1"},{"ts":%q,"thread_ts":%q,"text":"Reply preview from Slack","user":"U1"}]}}}`, parentTS, replyTS, parentTS)
			return
		}
		ts := r.Form.Get("ts")
		if r.Form.Get("item_id") != "C1" || (ts != parentTS && ts != replyTS) {
			t.Error("write did not target a fixture message")
		}
		switch r.URL.Path {
		case "/api/saved.add":
			states[ts] = "to_do"
			added = append(added, ts)
		case "/api/saved.update":
			if ts != parentTS || states[ts] != "to_do" || r.Form.Get("mark") != "completed" {
				t.Error("did not complete the first to-do")
			}
			states[ts] = "completed"
		case "/api/saved.delete":
			if ts != replyTS || states[ts] != "to_do" {
				t.Error("removed a different item or repeated removal")
			}
			delete(states, ts)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `{"ok":true}`)
	}))
	t.Cleanup(srv.Close)

	app := ui.NewApp()
	router := newWorkspaceRouter()
	router.Add(&WorkspaceContext{TeamID: "T1", Client: newTestClient(t, srv)})
	app.SetTodoService(todoService(router))
	app.SetChannelService(core.NewChannelService(core.ChannelServiceFuncs{
		Lookup: func(channel ids.ChannelID) (string, string, bool) {
			return "general", "channel", channel == "C1"
		},
	}))
	app.SetThreadService(core.NewThreadService(core.ThreadServiceFuncs{
		Fetch: func(channel ids.ChannelID, parent ids.ThreadTS) core.Msg {
			if channel != "C1" || parent != parentTS {
				t.Errorf("opened wrong thread: %s/%s", channel, parent)
			}
			return ui.ThreadRepliesLoadedMsg{ThreadTS: parentTS, Replies: []messages.MessageItem{
				{TS: replyTS, ThreadTS: parentTS, UserID: "U1", Text: "Original thread reply"},
				{TS: "1700000003.000300", ThreadTS: parentTS, UserID: "U1", Text: "Newer thread reply"},
			}}
		},
	}))
	app.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	app.Update(ui.WorkspaceSwitchedMsg{TeamID: "T1", Domain: "example", Channels: []sidebar.ChannelItem{{ID: "C1", Name: "general", Type: "channel"}}})
	app.Update(ui.ChannelSelectedMsg{ID: "C1", Name: "general", Type: "channel", TeamID: "T1"})
	app.Update(ui.MessagesLoadedMsg{ChannelID: "C1", Messages: []messages.MessageItem{
		{TS: parentTS, UserID: "U1", Text: "Selected in #general", ReplyCount: 2},
	}})
	key := func(r rune) {
		msg := tea.KeyPressMsg{Code: r}
		if r >= ' ' && r < 127 {
			msg.Text = string(r)
		}
		deliverDemo(t, app, msg, 0)
	}
	command := func(line, want string) {
		t.Helper()
		for _, r := range line {
			key(r)
		}
		key(tea.KeyEnter)
		if frame := ansi.Strip(app.View().Content); !strings.Contains(frame, want) {
			t.Fatalf("%s: missing %q:\n%s", line, want, frame)
		}
	}

	command(":todo", "Added to Slack to-dos")
	deliverDemo(t, app, ui.OpenLinkMsg{URL: "https://example.slack.com/archives/C1/p1700000002000200?thread_ts=" + parentTS}, 0)
	command(":todo", "Added to Slack to-dos")
	command(":todos", "Reply preview from Slack")
	if frame := ansi.Strip(app.View().Content); !strings.Contains(frame, "Channel preview from Slack") {
		t.Fatal("to-dos did not show the first page")
	}
	key('j')
	key(tea.KeyEnter)
	// :todo acts on the selection left by Enter. Its wire ref proves the jump
	// selected the older reply, not the parent or the most recent reply.
	command(":todo", "Added to Slack to-dos")
	mu.Lock()
	exactJump := slices.Equal(added, []string{parentTS, replyTS, replyTS})
	mu.Unlock()
	if !exactJump {
		t.Fatal("accepting the second to-do did not select the original reply")
	}
	command(":todos", "Reply preview from Slack")
	key('c')
	key(tea.KeyEscape)
	command(":todos", "Completed")
	key('j')
	key('d')
	key(tea.KeyEscape) // Decline; both rows still come back on reopen.
	command(":todos", "Reply preview from Slack")
	key('j')
	key('d')
	key(tea.KeyEnter)
	command(":todos", "Completed")
	if frame := ansi.Strip(app.View().Content); strings.Contains(frame, "Reply preview from Slack") {
		t.Fatal("removed reply still appears after reopen")
	}
}
