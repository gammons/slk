package main

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/ui"
	"github.com/gammons/slk/internal/ui/workspace"
)

// fakeEngine owns the workspaces prefixed with its name and records the
// calls routed to it.
type fakeEngine struct {
	name       string
	calls      []string
	background bool
	unread     []string
}

func (f *fakeEngine) engine(withDrafts bool) *engine {
	s := core.Services{
		Channel: core.NewChannelService(core.ChannelServiceFuncs{
			Fetch: func(ch ids.ChannelID, _ string) core.Msg {
				f.calls = append(f.calls, "fetch "+string(ch))
				return nil
			},
			Join: func(team ids.TeamID, ch ids.ChannelID, _ string) core.Msg {
				f.calls = append(f.calls, "join "+string(team)+" "+string(ch))
				return nil
			},
		}),
		Thread: core.NewThreadService(core.ThreadServiceFuncs{
			ListFetch: func(team ids.TeamID) core.Msg {
				f.calls = append(f.calls, "threads "+string(team))
				return nil
			},
		}),
		Unread: core.NewUnreadService(nil, func() []string { return f.unread }),
		Workspace: core.NewWorkspaceService(func(team string) core.Msg {
			if team == f.name+"/gone" {
				return nil
			}
			f.calls = append(f.calls, "switch "+team)
			return team
		}),
	}
	if withDrafts {
		s.Draft = core.NewDraftService(core.DraftServiceFuncs{})
	}
	return &engine{
		services:   s,
		owns:       func(team string) bool { return strings.HasPrefix(team, f.name+"/") },
		background: func(on bool) { f.background = on },
	}
}

func twoEngines(t *testing.T) (*engineRouter, *fakeEngine, *fakeEngine) {
	t.Helper()
	a, b := &fakeEngine{name: "a"}, &fakeEngine{name: "b"}
	r := newEngineRouter(a.engine(false), b.engine(false))
	if a.background || !b.background {
		t.Fatalf("at start: a background %v, b background %v; want only b", a.background, b.background)
	}
	return r, a, b
}

// Calls that name no workspace go to the active engine; calls that name
// one go to its owner, active or not.
func TestEngineRouterRoutes(t *testing.T) {
	r, a, b := twoEngines(t)
	s := r.Services()
	s.Channel.Fetch("!room", "room")
	s.Thread.ListFetch("b/home")
	s.Thread.ListFetch("nobody/home") // unowned: the active engine
	s.Channel.Join("b/home", "!new", "new")
	if want := []string{"fetch !room", "threads nobody/home"}; !slices.Equal(a.calls, want) {
		t.Errorf("a got %v, want %v", a.calls, want)
	}
	if want := []string{"threads b/home", "join b/home !new"}; !slices.Equal(b.calls, want) {
		t.Errorf("b got %v, want %v", b.calls, want)
	}
}

// Switching to another engine's workspace makes it active and
// backgrounds the one before; an unknown or refused workspace changes
// nothing.
func TestEngineRouterSwitch(t *testing.T) {
	r, a, b := twoEngines(t)
	s := r.Services()
	if msg := s.Workspace.Switch("b/space"); msg != "b/space" {
		t.Fatalf("switch returned %v", msg)
	}
	if r.activeIndex() != 1 || !a.background || b.background {
		t.Errorf("after switch: active %d, a background %v, b background %v", r.activeIndex(), a.background, b.background)
	}
	s.Channel.Fetch("!there", "there")
	if !slices.Contains(b.calls, "fetch !there") {
		t.Errorf("fetch after switch went elsewhere: b got %v", b.calls)
	}

	for _, team := range []string{"nobody/x", "a/gone"} {
		if msg := s.Workspace.Switch(team); msg != nil {
			t.Errorf("switch %q returned %v, want nil", team, msg)
		}
		if r.activeIndex() != 1 || !a.background || b.background {
			t.Errorf("switch %q changed the active engine", team)
		}
	}

	s.Workspace.Switch("a/home")
	if r.activeIndex() != 0 || a.background || !b.background {
		t.Errorf("switch back: active %d, a background %v, b background %v", r.activeIndex(), a.background, b.background)
	}
}

// The rail's unread dots are every engine's.
func TestEngineRouterUnreadWorkspaces(t *testing.T) {
	r, a, b := twoEngines(t)
	a.unread = []string{"a/home"}
	b.unread = []string{"b/space"}
	got := r.Services().Unread.UnreadWorkspaces()
	if want := []string{"a/home", "b/space"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// A port no engine offers stays nil, so the App keeps its own default
// (a nil DraftService turns draft sync off); one that some engine offers
// is routed, and an engine without it answers with a no-op.
func TestEngineRouterOffersOnlyWhatEnginesOffer(t *testing.T) {
	r, _, _ := twoEngines(t)
	s := r.Services()
	if s.Draft != nil || s.Message != nil {
		t.Errorf("unoffered ports routed: draft %v, message %v", s.Draft, s.Message)
	}
	if s.Channel == nil || s.Thread == nil || s.Unread == nil || s.Workspace == nil {
		t.Error("offered ports missing")
	}

	a, b := &fakeEngine{name: "a"}, &fakeEngine{name: "b"}
	s = newEngineRouter(a.engine(false), b.engine(true)).Services()
	if s.Draft == nil {
		t.Fatal("drafts offered by one engine but not routed")
	}
	if _, err := s.Draft.Load("a/home"); err == nil {
		t.Error("an engine without drafts should refuse a load")
	}
}

// fillServices leaves no port nil, and the router routes every port of a
// full bundle: neither can miss a field core.Services gains.
func TestEngineRouterCoversEveryPort(t *testing.T) {
	noNil := func(what string, s core.Services) {
		v := reflect.ValueOf(s)
		for i := range v.NumField() {
			if v.Field(i).IsNil() {
				t.Errorf("%s: %s is nil", what, v.Type().Field(i).Name)
			}
		}
	}
	full := fillServices(core.Services{})
	noNil("fillServices", full)
	r := newEngineRouter(&engine{services: full, owns: func(string) bool { return false }, background: func(bool) {}})
	noNil("Services", r.Services())
}

func items(ids ...string) []workspace.WorkspaceItem {
	out := make([]workspace.WorkspaceItem, len(ids))
	for i, id := range ids {
		out[i] = workspace.WorkspaceItem{ID: id}
	}
	return out
}

func itemIDs(items []workspace.WorkspaceItem) []string {
	var out []string
	for _, it := range items {
		out = append(out, it.ID)
	}
	return out
}

// Each engine's rail change becomes the whole rail, in engine order;
// other messages pass through untouched.
func TestRailMerger(t *testing.T) {
	m := newRailMerger(2)
	var sent []tea.Msg
	send := func(msg tea.Msg) { sent = append(sent, msg) }
	second, first := m.sender(1, send), m.sender(0, send)

	second(ui.WorkspacesChangedMsg{Items: items("b/home")})
	first(ui.WorkspacesChangedMsg{Items: items("a/home", "a/space")})
	second(ui.WorkspacesChangedMsg{Items: items("b/home", "b/space")})
	first(ui.ToastMsg{Text: "hi"})

	want := [][]string{
		{"b/home"},
		{"a/home", "a/space", "b/home"},
		{"a/home", "a/space", "b/home", "b/space"},
	}
	if len(sent) != 4 {
		t.Fatalf("sent %d messages, want 4", len(sent))
	}
	for i, w := range want {
		wc, ok := sent[i].(ui.WorkspacesChangedMsg)
		if !ok {
			t.Fatalf("message %d is %T", i, sent[i])
		}
		if got := itemIDs(wc.Items); !slices.Equal(got, w) {
			t.Errorf("rail %d: got %v, want %v", i, got, w)
		}
	}
	if toast, ok := sent[3].(ui.ToastMsg); !ok || toast.Text != "hi" {
		t.Errorf("toast not passed through: %#v", sent[3])
	}
}
