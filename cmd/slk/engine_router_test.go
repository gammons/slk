package main

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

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

// The bundle for a workspace on screen stays with the engine owning it
// when another becomes active; a call naming a workspace still goes to
// that workspace's engine.
func TestEngineRouterServicesFor(t *testing.T) {
	r, a, b := twoEngines(t)
	s := r.ServicesFor("a/home")
	s.Workspace.Switch("b/home")
	s.Channel.Fetch("!room", "room")
	s.Thread.ListFetch("nobody/home") // unowned: the bundle's engine
	s.Thread.ListFetch("b/home")
	if want := []string{"fetch !room", "threads nobody/home"}; !slices.Equal(a.calls, want) {
		t.Errorf("a got %v, want %v", a.calls, want)
	}
	if want := []string{"switch b/home", "threads b/home"}; !slices.Equal(b.calls, want) {
		t.Errorf("b got %v, want %v", b.calls, want)
	}
}

// A message goes out from the account whose workspace the App shows,
// even when a switch to another account runs before the send does, or has
// run but not reached the App yet.
func TestSendKeepsItsAccount(t *testing.T) {
	sent := make(chan string, 8)
	account := func(name string) *engine {
		return &engine{
			services: core.Services{
				Message: core.NewMessageService(core.MessageServiceFuncs{
					Send: func(_ ids.ChannelID, text string) core.Msg {
						sent <- name + ": " + text
						return nil
					},
				}),
				Workspace: core.NewWorkspaceService(func(team string) core.Msg {
					return ui.WorkspaceSwitchedMsg{TeamID: team}
				}),
			},
			owns:       func(team string) bool { return strings.HasPrefix(team, name+"/") },
			background: func(bool) {},
		}
	}
	r := newEngineRouter(account("a"), account("b"))
	app := ui.NewApp()
	installServices(app, r.Services())
	app.SetWorkspaceActivated(func(team string) { installServices(app, r.ServicesFor(team)) })
	app.Update(ui.WorkspaceReadyMsg{TeamID: "a/home", InitialActive: true})

	send := func(text string) tea.Cmd {
		_, cmd := app.Update(ui.SendMessageMsg{ChannelID: "!shared", Text: text})
		return cmd
	}
	expect := func(cmd tea.Cmd, want string) {
		t.Helper()
		runCmds(cmd)
		select {
		case got := <-sent:
			if got != want {
				t.Errorf("sent %q, want %q", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%q was not sent", want)
		}
	}

	queued := send("queued before the switch")
	switched := r.Services().Workspace.Switch("b/home")
	expect(queued, "a: queued before the switch")
	expect(send("typed before the App shows b"), "a: typed before the App shows b")
	app.Update(switched)
	expect(send("typed in b"), "b: typed in b")
}

// runCmds runs cmd and what it batches, each on its own goroutine as the
// runtime does, dropping the messages.
func runCmds(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	go func() {
		if batch, ok := cmd().(tea.BatchMsg); ok {
			for _, c := range batch {
				runCmds(c)
			}
		}
	}()
}

// The end of an account's startup opens its workspace only if the user
// has not switched meanwhile; a workspace of its own they switched to is
// sent again with its rooms.
func TestEngineRouterFinishStartup(t *testing.T) {
	ready := &ui.WorkspaceReadyMsg{TeamID: "a/home", InitialActive: true}
	for _, tc := range []struct {
		name     string
		switchTo string
		second   bool // the second account finishes, not the first
		want     []tea.Msg
	}{
		{name: "no switch", want: []tea.Msg{ui.WorkspaceReadyMsg{TeamID: "a/home", InitialActive: true}}},
		{name: "switched to the other account", switchTo: "b/home", want: []tea.Msg{ui.WorkspaceReadyMsg{TeamID: "a/home"}}},
		{name: "switched within the account", switchTo: "a/space", want: []tea.Msg{ui.WorkspaceReadyMsg{TeamID: "a/home"}, "a/space"}},
		{name: "second account, no switch", second: true},
		{name: "second account, chosen while loading", second: true, switchTo: "b/home", want: []tea.Msg{"b/home"}},
		{name: "second account, other chosen", second: true, switchTo: "a/space"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _, _ := twoEngines(t)
			if tc.switchTo != "" {
				r.switchTo(tc.switchTo)
			}
			var got []tea.Msg
			send := func(msg tea.Msg) { got = append(got, msg) }
			if tc.second {
				r.finishStartup(r.engines[1], nil, send)
			} else {
				r.finishStartup(r.engines[0], ready, send)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("sent %#v, want %#v", got, tc.want)
			}
		})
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
	m := newRailMerger(items("a/home"), items("b/home"))
	var sent []tea.Msg
	send := func(msg tea.Msg) { sent = append(sent, msg) }
	second, first := m.sender(1, send), m.sender(0, send)

	// The other engine's starting entries are there from the first change.
	second(ui.WorkspacesChangedMsg{Items: items("b/home")})
	first(ui.WorkspacesChangedMsg{Items: items("a/home", "a/space")})
	second(ui.WorkspacesChangedMsg{Items: items("b/home", "b/space")})
	first(ui.ToastMsg{Text: "hi"})

	want := [][]string{
		{"a/home", "b/home"},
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

// The merger shares no entries with the App, which writes to its own: not
// the ones it starts from, nor the ones it sends.
func TestRailMergerCopiesEntries(t *testing.T) {
	start := items("a/home")
	m := newRailMerger(start, items("b/home"))
	start[0].ID = "written by the App"
	var got []workspace.WorkspaceItem
	change := m.sender(1, func(msg tea.Msg) { got = msg.(ui.WorkspacesChangedMsg).Items })
	for range 2 {
		change(ui.WorkspacesChangedMsg{Items: items("b/home")})
		if ids, want := itemIDs(got), []string{"a/home", "b/home"}; !slices.Equal(ids, want) {
			t.Errorf("got %v, want %v", ids, want)
		}
		got[0].ID = "written by the App"
	}
}

// A rail is delivered before the next one is merged, so the last one
// delivered always has every engine's latest entries.
func TestRailMergerDeliversInOrder(t *testing.T) {
	m := newRailMerger(items("a/home"), items("b/home"))
	entered, release := make(chan struct{}), make(chan struct{})
	rails := make(chan []string, 2)
	slow := m.sender(0, func(msg tea.Msg) {
		close(entered)
		<-release
		rails <- itemIDs(msg.(ui.WorkspacesChangedMsg).Items)
	})
	fast := m.sender(1, func(msg tea.Msg) { rails <- itemIDs(msg.(ui.WorkspacesChangedMsg).Items) })

	go slow(ui.WorkspacesChangedMsg{Items: items("a/home", "a/space")})
	<-entered
	go fast(ui.WorkspacesChangedMsg{Items: items("b/home", "b/space")})
	select {
	case got := <-rails:
		t.Fatalf("%v overtook the rail being delivered", got)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	<-rails
	if got, want := <-rails, []string{"a/home", "a/space", "b/home", "b/space"}; !slices.Equal(got, want) {
		t.Errorf("last rail %v, want %v", got, want)
	}
}
