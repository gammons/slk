package ui

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/ui/messages"
)

const (
	todoParentTS = "1700000000.123400"
	todoReplyTS  = "1700000001.123456"
)

func todoTestApp(t *testing.T, opts ...testOpt) *App {
	t.Helper()
	a := newTestApp(t, append([]testOpt{withSize(148, 38), withActiveTeam("T1"), withActiveChannel("C1")}, opts...)...)
	a.focusedPanel = PanelMessages
	a.setChannelLookupFuncForTest(func(ch ids.ChannelID) (string, string, bool) {
		return "general", "channel", ch == "C1"
	})
	oldTick := toastTick
	toastTick = func(time.Duration, func(time.Time) tea.Msg) tea.Cmd { return nil }
	t.Cleanup(func() { toastTick = oldTick })
	return a
}

func todoPrompt(a *App, name string) tea.Cmd {
	a.Update(keyPress(':'))
	for _, r := range name {
		a.Update(keyPress(r))
	}
	_, cmd := a.Update(keyCode(tea.KeyEnter))
	return cmd
}

func todoFrame(t *testing.T, a *App, want string) string {
	t.Helper()
	frame := ansi.Strip(a.View().Content)
	if !strings.Contains(frame, want) {
		t.Fatalf("screen does not show %q (toast %q)", want, statusbarText(a))
	}
	return frame
}

func TestTodoPromptAddsExactChannelMessageAndReply(t *testing.T) {
	parent := messages.MessageItem{TS: todoParentTS, Text: "parent", UserID: "U1", ReplyCount: 1}
	reply := messages.MessageItem{TS: todoReplyTS, ThreadTS: todoParentTS, Text: "reply", UserID: "U2"}
	a := todoTestApp(t, withMessages(parent))
	a.messagepane.SelectByTS(todoParentTS)
	a.setThreadFetcherForTest(func(_ ids.ChannelID, ts ids.ThreadTS) core.Msg {
		return ThreadRepliesLoadedMsg{ThreadTS: string(ts), Replies: []messages.MessageItem{reply}}
	})
	var got []core.TodoRef
	a.SetTodoService(core.NewTodoService(core.TodoServiceFuncs{Add: func(team string, ref core.TodoRef) error {
		if team != "T1" {
			t.Errorf("Add workspace = %q, want T1", team)
		}
		got = append(got, ref)
		return nil
	}}))

	cmd := todoPrompt(a, "todo")
	if cmd == nil || len(got) != 0 || strings.Contains(statusbarText(a), "Added to Slack to-dos") {
		t.Fatalf(":todo did not queue an add without early success (toast %q)", statusbarText(a))
	}
	feed(t, a, cmd, 0)
	todoFrame(t, a, "Added to Slack to-dos")
	_, open := a.Update(keyCode(tea.KeyEnter))
	feed(t, a, open, 0)
	a.threadPanel.SelectByIndex(0)
	feed(t, a, todoPrompt(a, "todo"), 0)
	if want := []core.TodoRef{{ChannelID: "C1", MessageTS: todoParentTS}, {ChannelID: "C1", MessageTS: todoReplyTS}}; !slices.Equal(got, want) {
		t.Errorf("Add calls = %+v, want %+v", got, want)
	}
}

func TestTodoPromptRefusesInvisibleOrUnpersistedSelection(t *testing.T) {
	for _, tc := range []struct {
		name string
		view View
		msg  messages.MessageItem
		prep func(*App)
		want string
	}{
		{name: "Home", view: ViewAppHome, msg: messages.MessageItem{TS: todoParentTS}, want: "Select a message"},
		{name: "Drafts view", view: ViewDrafts, msg: messages.MessageItem{TS: todoParentTS}, want: "Select a message"},
		{name: "Hidden thread", prep: func(a *App) {
			a.threadPanel.SetThread(messages.MessageItem{TS: todoParentTS},
				[]messages.MessageItem{{TS: todoReplyTS, ThreadTS: todoParentTS}}, "C1", todoParentTS)
			a.threadPanel.SelectByIndex(0)
			a.focusedPanel = PanelThread
		}, want: "Select a message"},
		{name: "No ID", msg: messages.MessageItem{Text: "not persisted"}, want: "Select a message"},
		{name: "Local ID", msg: messages.MessageItem{TS: "local:1"}, want: "Select a message"},
		{name: "System notice", msg: messages.MessageItem{TS: todoParentTS, Subtype: "huddle_thread"}, want: "Select a message"},
		{name: "Ephemeral", msg: messages.MessageItem{TS: todoParentTS, Ephemeral: true}, want: "Only visible to you"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := todoTestApp(t, withView(tc.view), withMessages(tc.msg))
			a.messagepane.SelectByIndex(0)
			if tc.prep != nil {
				tc.prep(a)
			}
			a.SetTodoService(core.NewTodoService(core.TodoServiceFuncs{Add: func(string, core.TodoRef) error {
				t.Error("Add called without a visible, persisted selection")
				return nil
			}}))
			feed(t, a, todoPrompt(a, "todo"), 0)
			if !strings.Contains(statusbarText(a), tc.want) {
				t.Errorf("toast = %q, want %q", statusbarText(a), tc.want)
			}
		})
	}
}

func TestTodoPromptUnsupportedAndAddFailure(t *testing.T) {
	a := todoTestApp(t, withMessages(messages.MessageItem{TS: todoParentTS}))
	a.messagepane.SelectByIndex(0)
	for _, name := range []string{"todo", "todos"} {
		feed(t, a, todoPrompt(a, name), 0)
		todoFrame(t, a, "Slack to-dos are unavailable here")
	}
	a.SetTodoService(core.NewTodoService(core.TodoServiceFuncs{Add: func(string, core.TodoRef) error {
		return errors.New("private response")
	}}))
	feed(t, a, todoPrompt(a, "todo"), 0)
	if frame := todoFrame(t, a, "Could not add Slack to-do"); strings.Contains(frame, "private response") {
		t.Error("raw error exposed in frame")
	}
}

func TestTodosCompleteAndRemoveKeepExactIdentity(t *testing.T) {
	a := todoTestApp(t)
	parent := core.TodoRef{ChannelID: "C1", MessageTS: todoParentTS}
	reply := core.TodoRef{ChannelID: "C1", MessageTS: todoReplyTS}
	var completed, removed bool
	var completes, removes int
	a.SetTodoService(core.NewTodoService(core.TodoServiceFuncs{
		List: func(team string) ([]core.TodoItem, error) {
			if team != "T1" {
				t.Errorf("List workspace = %q, want T1", team)
			}
			rows := []core.TodoItem{{Ref: parent, Text: "<https://example.test|Project>\nnotes", Found: true, Completed: completed}}
			if !removed {
				rows = append(rows, core.TodoItem{Ref: reply, ThreadTS: todoParentTS})
			}
			return rows, nil
		},
		Complete: func(team string, ref core.TodoRef) error {
			completes++
			if team != "T1" || ref != parent {
				t.Errorf("Complete = %q/%+v, want T1/%+v", team, ref, parent)
			}
			completed = true
			return nil
		},
		Cancel: func(team string, ref core.TodoRef) error {
			removes++
			if team != "T1" || ref != reply {
				t.Errorf("Cancel = %q/%+v, want T1/%+v", team, ref, reply)
			}
			removed = true
			return nil
		},
	}))

	load := todoPrompt(a, "todos")
	todoFrame(t, a, "Loading to-dos…")
	feed(t, a, load, 0)
	for _, want := range []string{"#general", "[Open]", "Project notes", "Message unavailable", "Enter Open · c Complete · d Cancel · Esc Close"} {
		todoFrame(t, a, want)
	}
	_, complete := a.Update(keyPress('c'))
	if frame := todoFrame(t, a, "[Open]"); strings.Contains(frame, "[Completed]") {
		t.Error("row completed before Slack replied")
	}
	_, duplicate := a.Update(keyPress('c'))
	feed(t, a, duplicate, 0)
	a.Update(keyCode(tea.KeyDown))
	feed(t, a, complete, 0)
	todoFrame(t, a, "[Completed]  Project notes")
	a.Update(keyCode(tea.KeyUp))
	_, duplicate = a.Update(keyPress('c'))
	feed(t, a, duplicate, 0)
	if completes != 1 {
		t.Errorf("Complete called %d times, want one", completes)
	}

	a.Update(keyCode(tea.KeyDown))
	a.Update(keyPress('d'))
	todoFrame(t, a, "Remove to-do?")
	_, decline := a.Update(keyCode(tea.KeyEscape))
	feed(t, a, decline, 0)
	if removes != 0 {
		t.Fatal("decline dispatched removal")
	}
	feed(t, a, todoPrompt(a, "todos"), 0)
	todoFrame(t, a, "[Completed]")
	a.Update(keyCode(tea.KeyDown))
	a.Update(keyCode(tea.KeyBackspace))
	todoFrame(t, a, "Remove to-do?")
	_, confirm := a.Update(keyCode(tea.KeyEnter))
	feed(t, a, confirm, 0)
	todoFrame(t, a, "To-do removed")
	if removes != 1 {
		t.Errorf("Cancel called %d times, want one", removes)
	}
	feed(t, a, todoPrompt(a, "todos"), 0)
	if frame := todoFrame(t, a, "[Completed]"); strings.Contains(frame, "Message unavailable") {
		t.Error("removed row still present after reload")
	}
}

func TestTodosListAndMutationFailures(t *testing.T) {
	a := todoTestApp(t)
	mode := "error"
	failure := errors.New("private response")
	completes, removes := 0, 0
	a.SetTodoService(core.NewTodoService(core.TodoServiceFuncs{
		List: func(string) ([]core.TodoItem, error) {
			switch mode {
			case "error":
				return nil, failure
			case "empty":
				return nil, nil
			}
			return []core.TodoItem{
				{Ref: core.TodoRef{ChannelID: "C1", MessageTS: "not-a-timestamp"}},
				{Ref: core.TodoRef{ChannelID: "C1", MessageTS: todoParentTS}, Text: "Keep this task", Found: true},
			}, nil
		},
		Complete: func(string, core.TodoRef) error { completes++; return failure },
		Cancel:   func(string, core.TodoRef) error { removes++; return failure },
	}))
	feed(t, a, todoPrompt(a, "todos"), 0)
	todoFrame(t, a, "Could not load Slack to-dos")
	a.Update(keyCode(tea.KeyEscape))
	mode = "empty"
	feed(t, a, todoPrompt(a, "todos"), 0)
	todoFrame(t, a, "No message to-dos")
	_, cmd := a.Update(keyPress('c'))
	feed(t, a, cmd, 0)
	_, cmd = a.Update(keyCode(tea.KeyDelete))
	feed(t, a, cmd, 0)
	if completes != 0 || removes != 0 || a.confirmPrompt.IsVisible() {
		t.Fatal("empty list offered a mutation")
	}
	a.Update(keyCode(tea.KeyEscape))
	mode = "rows"
	feed(t, a, todoPrompt(a, "todos"), 0)
	_, cmd = a.Update(keyPress('c'))
	feed(t, a, cmd, 0)
	if frame := todoFrame(t, a, "Keep this task"); strings.Contains(frame, "Message unavailable") || strings.Contains(frame, "[Completed]") {
		t.Error("malformed row listed or failed completion changed state")
	}
	todoFrame(t, a, "Could not complete Slack to-do")
	a.Update(keyCode(tea.KeyDelete))
	_, cmd = a.Update(keyCode(tea.KeyEnter))
	feed(t, a, cmd, 0)
	todoFrame(t, a, "Could not remove Slack to-do")
	feed(t, a, todoPrompt(a, "todos"), 0)
	todoFrame(t, a, "Keep this task")
	if completes != 1 || removes != 1 {
		t.Errorf("write counts = %d complete, %d remove; want one each", completes, removes)
	}
}

func TestTodosEnterAndClickJumpToExactSource(t *testing.T) {
	parent := messages.MessageItem{TS: todoParentTS, UserID: "U1", Text: "parent", ReplyCount: 2}
	a := todoTestApp(t, withMessages(parent, messages.MessageItem{TS: "1700000003.000000", Text: "newer message"}))
	a.setChannelLookupFuncForTest(func(ch ids.ChannelID) (string, string, bool) {
		return string(ch), "channel", ch == "C1" || ch == "C2"
	})
	a.setChannelCacheReaderForTest(func(ch ids.ChannelID) []messages.MessageItem {
		if ch == "C2" {
			return []messages.MessageItem{parent}
		}
		return nil
	})
	a.setChannelSyncedAtReaderForTest(func(ids.ChannelID) int64 { return time.Now().Unix() })
	a.browserOpener = func(raw string) tea.Cmd {
		t.Errorf("opened known source in browser: %q", raw)
		return nil
	}
	a.setThreadFetcherForTest(func(_ ids.ChannelID, ts ids.ThreadTS) core.Msg {
		return ThreadRepliesLoadedMsg{ThreadTS: string(ts), Replies: []messages.MessageItem{
			{TS: todoReplyTS, ThreadTS: todoParentTS, Text: "exact reply"},
			{TS: "1700000002.000000", ThreadTS: todoParentTS, Text: "other reply"},
		}}
	})
	a.SetTodoService(core.NewTodoService(core.TodoServiceFuncs{List: func(string) ([]core.TodoItem, error) {
		return []core.TodoItem{
			{Ref: core.TodoRef{ChannelID: "C1", MessageTS: todoParentTS}, ThreadTS: todoParentTS, Text: "parent task", Found: true},
			{Ref: core.TodoRef{ChannelID: "C2", MessageTS: todoReplyTS}, ThreadTS: todoParentTS, Text: "reply task", Found: true,
				Permalink: "https://acme.slack.com/archives/C2/p1700000001123456?thread_ts=1700000000.123400"},
		}, nil
	}}))
	feed(t, a, todoPrompt(a, "todos"), 0)
	_, cmd := a.Update(keyCode(tea.KeyEnter))
	feed(t, a, cmd, 0)
	if msg, ok := a.messagepane.SelectedMessage(); !ok || msg.TS != todoParentTS || a.threadVisible {
		t.Fatalf("parent jump selected %+v, thread visible %v", msg, a.threadVisible)
	}
	feed(t, a, todoPrompt(a, "todos"), 0)
	frame := todoFrame(t, a, "reply task")
	for y, line := range strings.Split(frame, "\n") {
		if strings.Contains(line, "reply task") {
			_, cmd = a.Update(tea.MouseClickMsg{X: a.width / 2, Y: y, Button: tea.MouseLeft})
			break
		}
	}
	feed(t, a, cmd, 0)
	if got := a.threadPanel.SelectedReply(); a.activeChannelID != "C2" || !a.threadVisible || a.threadPanel.ChannelID() != "C2" || a.threadPanel.ThreadTS() != todoParentTS || got == nil || got.TS != todoReplyTS {
		t.Fatalf("reply jump selected %+v in %s/%s", got, a.threadPanel.ChannelID(), a.threadPanel.ThreadTS())
	}
}

func TestTodosOnlyOpensValidatedPermalinkForMissingChannel(t *testing.T) {
	const exact = "https://acme.slack.com/archives/C2/p1700000001123456?thread_ts=1700000000.123400&cid=C2"
	for _, tc := range []struct {
		name, link              string
		found, opens, noBrowser bool
	}{
		{name: "exact", link: exact, found: true, opens: true},
		{name: "not hydrated", link: exact},
		{name: "no permalink", found: true},
		{name: "no browser opener", link: exact, found: true, noBrowser: true},
		{name: "outside Slack", link: strings.Replace(exact, "slack.com", "example.test", 1), found: true},
		{name: "wrong channel", link: strings.Replace(exact, "/C2/", "/C3/", 1), found: true},
		{name: "wrong message", link: strings.Replace(exact, "1123456", "1123457", 1), found: true},
		{name: "wrong parent", link: strings.Replace(exact, "0.123400", "0.123401", 1), found: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := todoTestApp(t)
			var opened []string
			a.browserOpener = func(raw string) tea.Cmd { opened = append(opened, raw); return nil }
			if tc.noBrowser {
				a.browserOpener = nil
			}
			a.SetTodoService(core.NewTodoService(core.TodoServiceFuncs{List: func(string) ([]core.TodoItem, error) {
				return []core.TodoItem{{Ref: core.TodoRef{ChannelID: "C2", MessageTS: todoReplyTS}, ThreadTS: todoParentTS, Text: "source task", Found: tc.found, Permalink: tc.link}}, nil
			}}))
			feed(t, a, todoPrompt(a, "todos"), 0)
			todoFrame(t, a, "C2")
			_, cmd := a.Update(keyCode(tea.KeyEnter))
			feed(t, a, cmd, 0)
			if tc.opens {
				if !slices.Equal(opened, []string{exact}) || strings.Contains(ansi.Strip(a.View().Content), "source task") {
					t.Errorf("fallback did not open exact URL and dismiss list: %v", opened)
				}
			} else {
				if len(opened) != 0 {
					t.Errorf("opened unsafe or unavailable source %v", opened)
				}
				todoFrame(t, a, "Source message unavailable")
				todoFrame(t, a, "Enter Open")
			}
			if a.activeChannelID != "C1" || a.threadVisible {
				t.Error("browser fallback navigated in app")
			}
		})
	}
}

func TestTodosDropsOldLoadsAndCompletionAfterReopen(t *testing.T) {
	a := todoTestApp(t)
	text := "Old task"
	a.SetTodoService(core.NewTodoService(core.TodoServiceFuncs{
		List: func(team string) ([]core.TodoItem, error) {
			return []core.TodoItem{{Ref: core.TodoRef{ChannelID: "C1", MessageTS: todoParentTS}, Text: text + " in " + team, Found: true}}, nil
		},
		Complete: func(team string, ref core.TodoRef) error {
			if team != "T1" || ref != (core.TodoRef{ChannelID: "C1", MessageTS: todoParentTS}) {
				t.Errorf("delayed completion changed workspace or target: %q/%+v", team, ref)
			}
			return nil
		},
	}))
	old := drainBatch(todoPrompt(a, "todos"))
	a.Update(keyCode(tea.KeyEscape))
	text = "First fresh task"
	feed(t, a, todoPrompt(a, "todos"), 0)
	for _, msg := range old {
		a.Update(msg)
	}
	todoFrame(t, a, "First fresh task in T1")
	_, complete := a.Update(keyPress('c'))
	a.Update(WorkspaceSwitchedMsg{TeamID: "T2"})
	if strings.Contains(ansi.Strip(a.View().Content), "First fresh task") {
		t.Fatal("workspace switch left list visible")
	}
	text = "Second fresh task"
	feed(t, a, todoPrompt(a, "todos"), 0)
	todoFrame(t, a, "Second fresh task in T2")
	a.Update(WorkspaceSwitchedMsg{TeamID: "T1"})
	text = "Third fresh task"
	feed(t, a, todoPrompt(a, "todos"), 0)
	feed(t, a, complete, 0)
	if frame := todoFrame(t, a, "Third fresh task in T1"); strings.Contains(frame, "[Completed]") {
		t.Error("old completion changed the row in a new list")
	}
}

func TestTodosStaleRemovalConfirmationNeverDispatches(t *testing.T) {
	for _, dispatchEarly := range []bool{false, true} {
		a := todoTestApp(t)
		a.SetTodoService(core.NewTodoService(core.TodoServiceFuncs{
			List: func(string) ([]core.TodoItem, error) {
				return []core.TodoItem{{Ref: core.TodoRef{ChannelID: "C1", MessageTS: todoParentTS}}}, nil
			},
			Cancel: func(team string, ref core.TodoRef) error {
				t.Errorf("stale confirmation dispatched Cancel for %q/%+v", team, ref)
				return nil
			},
		}))
		feed(t, a, todoPrompt(a, "todos"), 0)
		a.Update(keyPress('d'))
		todoFrame(t, a, "Remove to-do?")
		var confirm tea.Cmd
		if dispatchEarly {
			_, confirm = a.Update(keyCode(tea.KeyEnter))
		}
		a.Update(WorkspaceSwitchedMsg{TeamID: "T2"})
		a.Update(WorkspaceSwitchedMsg{TeamID: "T1"})
		if strings.Contains(ansi.Strip(a.View().Content), "Remove to-do?") {
			t.Fatal("workspace switch left confirmation visible")
		}
		if !dispatchEarly {
			_, confirm = a.Update(keyCode(tea.KeyEnter))
		}
		feed(t, a, confirm, 0)
	}
}

func TestTodosDropsDeferredNavigationAfterWorkspaceSwitch(t *testing.T) {
	for _, tc := range []struct {
		name string
		dest ids.ChannelID
	}{
		{"history in current channel", "C1"},
		{"channel selection", "C2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := todoTestApp(t)
			a.setChannelLookupFuncForTest(func(ch ids.ChannelID) (string, string, bool) {
				return string(ch), "channel", ch == "C1" || ch == "C2"
			})
			setChannelFetchAroundForTest(a, func(ch ids.ChannelID, ts ids.MessageTS) core.Msg {
				if ch != "C1" || ts != todoParentTS {
					t.Errorf("history fetch changed target: %q/%q", ch, ts)
				}
				return MessagesAroundLoadedMsg{ChannelID: "C1", TargetTS: todoParentTS, Messages: []messages.MessageItem{
					{TS: todoParentTS, Text: "old target"},
				}}
			})
			a.SetTodoService(core.NewTodoService(core.TodoServiceFuncs{List: func(string) ([]core.TodoItem, error) {
				return []core.TodoItem{{Ref: core.TodoRef{ChannelID: tc.dest, MessageTS: todoParentTS}, Found: true}}, nil
			}}))
			feed(t, a, todoPrompt(a, "todos"), 0)
			_, jump := a.Update(keyCode(tea.KeyEnter))
			results := drainBatch(jump)
			if len(results) == 0 {
				t.Fatal("expected a deferred source jump")
			}

			a.Update(WorkspaceSwitchedMsg{TeamID: "T2"})
			a.Update(WorkspaceSwitchedMsg{TeamID: "T1"})
			a.Update(ChannelSelectedMsg{ID: "C1", Name: "general", Type: "channel", TeamID: "T1"})
			a.messagepane.SetMessages([]messages.MessageItem{{TS: todoReplyTS, Text: "current message"}})
			a.messagepane.SelectByTS(todoReplyTS)
			for _, msg := range results {
				a.Update(msg)
			}
			selected, ok := a.messagepane.SelectedMessage()
			if a.activeChannelID != "C1" || !ok || selected.TS != todoReplyTS {
				t.Errorf("obsolete jump changed channel or selection: %q/%+v", a.activeChannelID, selected)
			}
		})
	}
}
