// internal/ui/thread_follow_test.go
//
// Following and unfollowing a thread: the M key, :unfollow and :follow,
// which thread each view names, and what the result does to the screen.
package ui

import (
	"errors"
	"slices"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/ui/messages"
)

type followCall struct {
	channelID, threadTS string
	follow              bool
}

// followApp returns an App on T1/C1 that records the follow changes it
// asks for and answers each with err.
func followApp(t *testing.T, err error, opts ...testOpt) (*App, *[]followCall) {
	t.Helper()
	opts = append([]testOpt{withActiveChannel("C1"), withActiveTeam("T1")}, opts...)
	a := newTestApp(t, opts...)
	calls := &[]followCall{}
	a.SetThreadService(core.NewThreadService(core.ThreadServiceFuncs{
		SetFollowed: func(_ ids.TeamID, ch ids.ChannelID, ts ids.ThreadTS, follow bool) core.Cmd {
			*calls = append(*calls, followCall{string(ch), string(ts), follow})
			return func() core.Msg {
				return ThreadFollowSetMsg{TeamID: "T1", ChannelID: ch, ThreadTS: ts, Follow: follow, Err: err}
			}
		},
	}))
	return a, calls
}

func wantFollowCall(t *testing.T, calls []followCall, want followCall) {
	t.Helper()
	if len(calls) != 1 || calls[0] != want {
		t.Fatalf("follow changes = %+v, want only %+v", calls, want)
	}
}

func TestUnfollowKey_NamesTheThreadOnScreen(t *testing.T) {
	for _, tc := range []struct {
		name  string
		opts  []testOpt
		setup func(*App)
		want  followCall
	}{
		{
			name: "focused thread pane, whatever channel is active",
			setup: func(a *App) {
				a.threadPanel.SetThread(messages.MessageItem{TS: "2.0"}, nil, "C2", "2.0")
				a.threadVisible = true
				a.focusedPanel = PanelThread
			},
			want: followCall{"C2", "2.0", false},
		},
		{
			name:  "threads view row",
			opts:  []testOpt{withThreadsView([]core.ThreadSummary{{ChannelID: "C3", ThreadTS: "3.0"}})},
			setup: func(a *App) { a.view, a.focusedPanel = ViewThreads, PanelMessages },
			want:  followCall{"C3", "3.0", false},
		},
		{
			name: "activity thread row",
			setup: func(a *App) {
				a.view, a.focusedPanel = ViewActivity, PanelMessages
				a.activityView.SetItems([]core.ActivityItem{{Key: "k", ChannelID: "C4", TS: "4.5", ThreadTS: "4.0"}})
			},
			want: followCall{"C4", "4.0", false},
		},
		{
			name:  "reply also sent to the channel",
			opts:  []testOpt{withMessages(messages.MessageItem{TS: "5.5", ThreadTS: "5.0"})},
			setup: func(a *App) { a.focusedPanel = PanelMessages },
			want:  followCall{"C1", "5.0", false},
		},
		{
			name:  "message with no replies yet",
			opts:  []testOpt{withMessages(messages.MessageItem{TS: "6.0"})},
			setup: func(a *App) { a.focusedPanel = PanelMessages },
			want:  followCall{"C1", "6.0", false},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, calls := followApp(t, nil, tc.opts...)
			tc.setup(a)
			a.Update(keyPress('M'))
			wantFollowCall(t, *calls, tc.want)
		})
	}
}

// threadsBackend answers like Slack: a thread's replies, and a threads list
// that holds only what is still followed.
type threadsBackend struct {
	followed []core.ThreadSummary
	calls    []followCall
}

func (b *threadsBackend) service() core.ThreadService {
	return core.NewThreadService(core.ThreadServiceFuncs{
		Fetch: func(_ ids.ChannelID, ts ids.ThreadTS) core.Msg {
			reply := messages.MessageItem{TS: string(ts) + "5", ThreadTS: string(ts), Text: "reply"}
			return ThreadRepliesLoadedMsg{ThreadTS: string(ts), Replies: []messages.MessageItem{reply}}
		},
		ListFetch: func(team ids.TeamID) core.Msg {
			return ThreadsListLoadedMsg{TeamID: string(team), Summaries: slices.Clone(b.followed), SubscriptionsAvailable: true}
		},
		SetFollowed: func(_ ids.TeamID, ch ids.ChannelID, ts ids.ThreadTS, follow bool) core.Cmd {
			b.calls = append(b.calls, followCall{string(ch), string(ts), follow})
			b.followed = slices.DeleteFunc(b.followed, func(s core.ThreadSummary) bool {
				return s.ChannelID == string(ch) && s.ThreadTS == string(ts)
			})
			return func() core.Msg {
				return ThreadFollowSetMsg{TeamID: "T1", ChannelID: ch, ThreadTS: ts, Follow: follow}
			}
		},
	})
}

// settle runs cmd and whatever its messages lead to, apart from timers
// such as the one that takes a toast down.
func settle(a *App, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	select {
	case msg := <-done:
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, c := range batch {
				settle(a, c)
			}
			return
		}
		_, next := a.Update(msg)
		settle(a, next)
	case <-time.After(250 * time.Millisecond):
	}
}

// Threads opened the way a user opens them, from each view, with M pressed
// inside. The thread stays on screen once it leaves the Threads list, so
// pressing M again cannot reach the next one.
func TestUnfollowKey_InsideAnOpenThread(t *testing.T) {
	for name, enter := range map[string]func(*App){
		"from a channel": func(a *App) { a.focusedPanel = PanelMessages },
		"from the threads view": func(a *App) {
			_, cmd := a.Update(ThreadsViewActivatedMsg{})
			settle(a, cmd)
		},
		"from activity": func(a *App) {
			a.Update(ActivityViewActivatedMsg{})
			a.Update(ActivityListLoadedMsg{TeamID: "T1", Items: []core.ActivityItem{
				{Key: "k", Type: "thread_v2", ChannelID: "C1", TS: "1.05", ThreadTS: "1.0"},
			}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			a := newTestApp(t, withWindowSize(160, 40), withActiveChannel("C1"), withActiveTeam("T1"),
				withMessages(messages.MessageItem{TS: "1.0", ThreadTS: "1.0", ReplyCount: 1, Text: "parent"}))
			a.threadsDirtyDebounce = time.Millisecond
			backend := &threadsBackend{followed: []core.ThreadSummary{
				{ChannelID: "C1", ThreadTS: "1.0", ParentTS: "1.0", ParentText: "parent", ReplyCount: 1},
				{ChannelID: "C2", ThreadTS: "2.0", ParentTS: "2.0", ParentText: "next", ReplyCount: 1},
			}}
			a.SetThreadService(backend.service())
			enter(a)
			_, cmd := a.Update(keyCode(tea.KeyEnter))
			settle(a, cmd)
			if a.focusedPanel != PanelThread {
				t.Fatalf("precondition: focus is on panel %v, want the thread", a.focusedPanel)
			}

			for range 2 {
				_, cmd = a.Update(keyPress('M'))
				settle(a, cmd)
			}

			want := followCall{"C1", "1.0", false}
			if len(backend.calls) != 2 || backend.calls[0] != want || backend.calls[1] != want {
				t.Errorf("follow changes = %+v, want %+v both times", backend.calls, want)
			}
			if got := a.threadPanel.ThreadTS(); got != "1.0" || !a.threadVisible {
				t.Errorf("thread on screen = %q (visible %v), want it left on 1.0", got, a.threadVisible)
			}
		})
	}
}

// Each of these has a channel message selected behind it, which the key
// must not act on.
func TestUnfollowKey_RefusesWithoutAThreadOnScreen(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*App)
	}{
		{"activity row outside a thread", func(a *App) {
			a.view = ViewActivity
			a.activityView.SetItems([]core.ActivityItem{{Key: "k", ChannelID: "C4", TS: "4.5"}})
		}},
		{"empty threads view", func(a *App) { a.view = ViewThreads }},
		{"drafts view", func(a *App) { a.view = ViewDrafts }},
		{"sidebar", func(a *App) { a.focusedPanel = PanelSidebar }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, calls := followApp(t, nil, withMessages(testMessageItems(1)...))
			a.focusedPanel = PanelMessages
			tc.setup(a)
			a.Update(keyPress('M'))
			if len(*calls) != 0 {
				t.Fatalf("follow changes = %+v, want none", *calls)
			}
			if got := statusbarText(a); !containsToast(got, "No thread selected") {
				t.Errorf("statusbar = %q, want a No thread selected toast", got)
			}
		})
	}
}

// Slack does not know an ephemeral message's ts.
func TestUnfollowKey_RefusesAnEphemeralMessage(t *testing.T) {
	a, calls := followApp(t, nil, withMessages(messages.MessageItem{TS: "1.0", Ephemeral: true}))
	focusMessages(t, a)

	a.Update(keyPress('M'))

	if len(*calls) != 0 {
		t.Fatalf("follow changes = %+v, want none", *calls)
	}
}

func TestFollowCommands_SetTheirOwnDirection(t *testing.T) {
	for name, follow := range map[string]bool{"follow": true, "unfollow": false} {
		t.Run(name, func(t *testing.T) {
			a, calls := followApp(t, nil, withMessages(messages.MessageItem{TS: "1.0"}))
			focusMessages(t, a)
			executeCommand(a, name)
			wantFollowCall(t, *calls, followCall{"C1", "1.0", follow})
		})
	}
}

// Slack could take two requests for a thread in either order, so the
// second waits for the first.
func TestFollow_LastChoiceIsSentAfterTheFirstAnswer(t *testing.T) {
	a, calls := followApp(t, nil, withMessages(messages.MessageItem{TS: "1.0"}))
	focusMessages(t, a)
	_, first := a.Update(keyPress('M'))
	if cmd := executeCommand(a, "follow"); cmd != nil || len(*calls) != 1 {
		t.Fatalf("follow changes = %+v while the first is in flight, want only it", *calls)
	}

	_, second := a.Update(deliveredMsgs[ThreadFollowSetMsg](t, first)[0])
	if want := (followCall{"C1", "1.0", true}); len(*calls) != 2 || (*calls)[1] != want {
		t.Fatalf("follow changes = %+v, want %+v sent second", *calls, want)
	}
	a.Update(deliveredMsgs[ThreadFollowSetMsg](t, second)[0])

	if got := statusbarText(a); !containsToast(got, "Following thread") {
		t.Errorf("statusbar = %q, want the last choice reported", got)
	}
	executeCommand(a, "unfollow")
	if len(*calls) != 3 {
		t.Errorf("follow changes = %+v, want a third once nothing is in flight", *calls)
	}
}

// The queued choice may still fail, so the list has to show the accepted
// one already.
func TestFollow_AcceptedChoiceRefreshesTheListWhileAnotherWaits(t *testing.T) {
	a, _ := followApp(t, nil, withMessages(messages.MessageItem{TS: "1.0"}))
	focusMessages(t, a)
	_, first := a.Update(keyPress('M'))
	executeCommand(a, "follow")

	_, cmd := a.Update(deliveredMsgs[ThreadFollowSetMsg](t, first)[0])

	if dirty := deliveredMsgs[ThreadsListDirtyMsg](t, cmd); len(dirty) != 1 || dirty[0].TeamID != "T1" {
		t.Errorf("list refreshes = %+v, want one for T1", dirty)
	}
}

func TestThreadFollowSet_ReportsAndRefreshesTheThreadsList(t *testing.T) {
	for _, tc := range []struct {
		follow bool
		toast  string
	}{{true, "Following thread"}, {false, "Unfollowed thread"}} {
		a, _ := followApp(t, nil)
		_, cmd := a.Update(ThreadFollowSetMsg{TeamID: "T1", Follow: tc.follow})
		if got := statusbarText(a); !containsToast(got, tc.toast) {
			t.Errorf("statusbar = %q, want %q", got, tc.toast)
		}
		if dirty := deliveredMsgs[ThreadsListDirtyMsg](t, cmd); len(dirty) != 1 || dirty[0].TeamID != "T1" {
			t.Errorf("list refreshes = %+v, want one for T1", dirty)
		}
	}
}

func TestThreadFollowSet_RefusalIsShown(t *testing.T) {
	a, _ := followApp(t, nil)

	a.Update(ThreadFollowSetMsg{TeamID: "T1", Err: errors.New("team_is_restricted")})

	if got := statusbarText(a); !containsToast(got, "Couldn't unfollow thread: team_is_restricted") {
		t.Errorf("statusbar = %q, want the failure and Slack's reason", got)
	}
}

// Matrix and the demo have no thread subscriptions to change.
func TestUnfollow_UnavailableBackendSaysSo(t *testing.T) {
	a := newTestApp(t, withActiveChannel("C1"), withActiveTeam("T1"), withMessages(messages.MessageItem{TS: "1.0"}))
	focusMessages(t, a)

	var _ tea.Cmd = executeCommand(a, "unfollow")

	if got := statusbarText(a); !containsToast(got, "Following threads is not available here") {
		t.Errorf("statusbar = %q, want the unavailable toast", got)
	}
}
