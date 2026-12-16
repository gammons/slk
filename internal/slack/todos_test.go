package slackclient

import (
	"context"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/gammons/slk/internal/core"
)

func TestListTodosUsesNativeList(t *testing.T) {
	c, ds := newDraftServer(t, map[string][]string{
		"saved.list": {
			`{"ok":true,"saved_items":[{"item_type":"message","item_id":"C1","ts":"1700000001.000100","todo_state":"to_do"},{"item_type":"reminder","item_id":"C1","ts":"1700000008.000800","todo_state":"to_do"},{"item_type":"message","item_id":"C1","ts":"1700000009.000900","todo_state":"saved"},{"item_type":"message","item_id":"C1","ts":1700000010,"todo_state":"to_do"}],"response_metadata":{"next_cursor":"second="}}`,
			`{"ok":true,"saved_items":[{"item_type":"message","item_id":"C1","ts":"1700000001.000100","todo_state":"completed"},{"item_type":"message","item_id":"C1","ts":"1700000002.000200","todo_state":"completed"},{"item_type":"message","item_id":"C2","ts":"1700000003.000300","todo_state":"to_do"}]}`,
		},
		"messages.list": {`{"ok":true,"messages_data":{"C1":{"messages":[{"ts":"1700000001.000100","thread_ts":"1700000001.000100","text":"parent *body*","user":"U1"},{"ts":"1700000002.000200","thread_ts":"1700000001.000100","text":"reply\nbody","user":"U2"}]}}}`},
	})
	c.teamURL = "https://example.slack.com/"
	rows, err := c.ListTodos(context.Background())
	want := []core.TodoItem{
		{Ref: core.TodoRef{ChannelID: "C1", MessageTS: "1700000001.000100"}, Found: true, Text: "parent *body*", Permalink: "https://example.slack.com/archives/C1/p1700000001000100"},
		{Ref: core.TodoRef{ChannelID: "C1", MessageTS: "1700000002.000200"}, Found: true, Completed: true, Text: "reply\nbody", ThreadTS: "1700000001.000100", Permalink: "https://example.slack.com/archives/C1/p1700000002000200?thread_ts=1700000001.000100&cid=C1"},
		{Ref: core.TodoRef{ChannelID: "C2", MessageTS: "1700000003.000300"}},
	}
	if err != nil || !reflect.DeepEqual(rows, want) {
		t.Fatalf("ListTodos = %+v, %v; want %+v", rows, err, want)
	}
	pages := ds.forms["saved.list"]
	if len(pages) != 2 || pages[0].Has("cursor") || pages[1].Get("cursor") != "second=" {
		t.Fatalf("saved.list pagination = %v", pages)
	}
	for _, form := range pages {
		if form.Get("filter") != "todo_with_completed" || form.Get("limit") != "50" {
			t.Errorf("unexpected saved.list query: %v", form)
		}
	}
	hydrate := ds.forms["messages.list"]
	if len(hydrate) != 1 || hydrate[0].Get("message_ids") != `[{"channel":"C1","timestamps":["1700000001.000100","1700000002.000200"]},{"channel":"C2","timestamps":["1700000003.000300"]}]` {
		t.Errorf("messages.list did not batch exact refs: %v", hydrate)
	}
}

func TestListTodosErrorAndUnavailableCases(t *testing.T) {
	const row = `{"ok":true,"saved_items":[{"item_type":"message","item_id":"C1","ts":"1700000001.000100","todo_state":"completed"}]}`
	for _, tc := range []struct {
		name      string
		list      []string
		hydration []string
		wantErr   bool
		wantRows  int
	}{
		{name: "empty", list: []string{`{"ok":true,"saved_items":[]}`}},
		{name: "repeat cursor", list: []string{
			`{"ok":true,"response_metadata":{"next_cursor":"same"}}`,
			`{"ok":true,"response_metadata":{"next_cursor":"same"}}`,
			`{"ok":true}`,
		}, wantErr: true},
		{name: "denied list", list: []string{`{"ok":false,"error":"invalid_auth","more":"PRIVATE BODY"}`}, wantErr: true},
		{name: "denied hydration", list: []string{row}, hydration: []string{`{"ok":false,"error":"no_permission"}`}, wantRows: 1},
		{name: "tombstone", list: []string{row}, hydration: []string{
			`{"ok":true,"messages_data":{"C1":{"messages":[{"ts":"1700000001.000100","subtype":"tombstone","text":"This message was deleted."}]}}}`,
		}, wantRows: 1},
		{name: "deleted message", list: []string{row}, hydration: []string{
			`{"ok":true,"messages_data":{"C1":{"messages":[{"ts":"1700000001.000100","subtype":"message_deleted"}]}}}`,
		}, wantRows: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, ds := newDraftServer(t, map[string][]string{"saved.list": tc.list, "messages.list": tc.hydration})
			c.teamURL = "https://example.slack.com/"
			rows, err := c.ListTodos(context.Background())
			if (err != nil) != tc.wantErr || len(rows) != tc.wantRows || (err != nil && strings.Contains(err.Error(), "PRIVATE BODY")) {
				t.Fatalf("ListTodos = %+v, %v", rows, err)
			}
			want := core.TodoItem{Ref: core.TodoRef{ChannelID: "C1", MessageTS: "1700000001.000100"}, Completed: true}
			if tc.wantRows != 0 && rows[0] != want {
				t.Errorf("unavailable to-do = %+v, want %+v", rows[0], want)
			}
			if tc.name == "repeat cursor" && len(ds.forms["saved.list"]) != 2 {
				t.Errorf("made %d requests on repeated cursor", len(ds.forms["saved.list"]))
			}
		})
	}
}

func TestTodoWritesTargetOnlyExactMessage(t *testing.T) {
	ref := core.TodoRef{ChannelID: "C1", MessageTS: "1700000002.000200"}
	c, ds := newDraftServer(t, map[string][]string{
		"saved.add":    {`{"ok":true,"item":{"todo_state":"to_do"}}`},
		"saved.update": {`{"ok":true,"item":{"todo_state":"completed"}}`},
		"saved.delete": {`{"ok":true}`},
	})
	for _, tc := range []struct {
		method string
		call   func(context.Context, core.TodoRef) error
		extra  url.Values
	}{
		{"saved.add", c.AddTodo, url.Values{"todo_state": {"to_do"}}},
		{"saved.update", c.CompleteTodo, url.Values{"mark": {"completed"}, "todo_state": {"completed"}, "date_due": {"0"}}},
		{"saved.delete", c.CancelTodo, nil},
	} {
		if err := tc.call(context.Background(), ref); err != nil {
			t.Fatalf("%s: %v", tc.method, err)
		}
		forms := ds.forms[tc.method]
		if len(forms) != 1 {
			t.Fatalf("%s requests = %d, want one", tc.method, len(forms))
		}
		want := url.Values{"item_type": {"message"}, "item_id": {"C1"}, "ts": {"1700000002.000200"}}
		for k, v := range tc.extra {
			want[k] = v
		}
		for k, v := range want {
			if !reflect.DeepEqual(forms[0][k], v) {
				t.Errorf("%s %s = %v, want %v", tc.method, k, forms[0][k], v)
			}
		}
		if tc.method == "saved.add" && forms[0].Has("date_due") || tc.method == "saved.delete" && (forms[0].Has("date_due") || forms[0].Has("todo_state") || forms[0].Has("mark")) {
			t.Errorf("%s sent unrelated action fields", tc.method)
		}
	}
}

func TestTodoWritesRejectMalformedRefsAndUnconfirmedStates(t *testing.T) {
	c, ds := newDraftServer(t, map[string][]string{
		"saved.add":    {`{"ok":false,"error":"no_permission","more":"PRIVATE BODY"}`},
		"saved.update": {`{"ok":true,"item":{"todo_state":"to_do"}}`},
	})
	for _, ref := range []core.TodoRef{{}, {ChannelID: "C1", MessageTS: "1e5"}, {ChannelID: "C1", MessageTS: "1700000001.10000x"}} {
		for _, call := range []func(context.Context, core.TodoRef) error{c.AddTodo, c.CompleteTodo, c.CancelTodo} {
			if err := call(context.Background(), ref); err == nil {
				t.Errorf("accepted malformed ref: %+v", ref)
			}
		}
	}
	ref := core.TodoRef{ChannelID: "C1", MessageTS: "1700000002.000200"}
	for _, call := range []func(context.Context, core.TodoRef) error{c.AddTodo, c.CompleteTodo} {
		if err := call(context.Background(), ref); err == nil || strings.Contains(err.Error(), "PRIVATE BODY") {
			t.Errorf("unconfirmed action did not return a safe error: %v", err)
		}
	}
	if len(ds.forms["saved.add"]) != 1 || len(ds.forms["saved.update"]) != 1 || len(ds.forms) != 2 {
		t.Errorf("invalid or refused operations sent extra requests")
	}
}
