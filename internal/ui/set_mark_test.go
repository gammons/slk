// internal/ui/set_mark_test.go
//
// Tests for the m chord: arming, the mark letter, silent
// cancel on non-letters, the preview snapshot, and the no-selection /
// failed-persist toasts.
package ui

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/sidebar"
)

func setMarkTestApp(t *testing.T) *App {
	t.Helper()
	app := NewApp()
	app.activeTeamID = "T1"
	app.activeChannelID = "C1"
	// Message marks come from the content panes; the sidebar (NewApp's
	// default focus) sets channel marks instead.
	app.focusedPanel = PanelMessages
	app.setChannelLookupFuncForTest(func(channelID ids.ChannelID) (string, string, bool) {
		return "general", "channel", true
	})
	return app
}

// pressMarkChord presses m and then the mark letter through
// App.Update, returning the cmd the letter produced (nil for a
// successful record).
func pressMarkChord(app *App, letter rune) tea.Cmd {
	app.Update(keyPress('m'))
	_, cmd := app.Update(keyPress(letter))
	return cmd
}

// The excerpt is cut by characters: a Cyrillic letter is two bytes, and a cut
// between them left a broken character before the ellipsis.
func TestSetMark_LongExcerptIsCutBetweenCharacters(t *testing.T) {
	for name, text := range map[string]string{
		"cyrillic":    "a" + strings.Repeat("ж", 150),
		"japanese":    strings.Repeat("日", 150),
		"short lines": strings.Repeat("да\n", 50),
	} {
		t.Run(name, func(t *testing.T) {
			app := setMarkTestApp(t)
			app.messagepane.SetMessages([]messages.MessageItem{{TS: "1.0", UserName: "alice", Text: text}})
			app.messagepane.SelectByTS("1.0")

			pressMarkChord(app, 'a')

			m, ok, _ := app.marks.Load("T1", "a")
			if !ok {
				t.Fatal("mark a was not recorded")
			}
			if want := string([]rune(text)[:100]) + "…"; m.Excerpt != want {
				t.Errorf("excerpt = %q, want %q", m.Excerpt, want)
			}
		})
	}
}

func TestSetMark_ChannelMessageRecordsLocationAndSnapshot(t *testing.T) {
	app := setMarkTestApp(t)
	app.messagepane.SetMessages([]messages.MessageItem{
		{TS: "1.0", UserName: "alice", Text: "hello world"},
		{TS: "2.0", UserName: "bob", Text: "second"},
	})
	app.messagepane.SelectByTS("1.0")

	if cmd := pressMarkChord(app, 'a'); cmd != nil {
		t.Fatalf("marking returned a cmd: %v", cmd)
	}

	m, ok, _ := app.marks.Load("T1", "a")
	if !ok {
		t.Fatal("mark a not recorded")
	}
	if m.ChannelID != "C1" || m.MessageTS != "1.0" || m.ThreadTS != "" {
		t.Fatalf("mark location = %+v, want C1 / message 1.0", m)
	}
	// The preview snapshot is captured at mark time.
	if m.ChannelName != "general" || m.AuthorName != "alice" || m.Excerpt != "hello world" {
		t.Fatalf("mark snapshot = %+v, want general / alice / hello world", m)
	}
	if app.pendingMark {
		t.Fatal("pendingMark must be cleared after the chord")
	}
}

func TestSetMark_ThreadReplyRecordsThreadAndReply(t *testing.T) {
	app := setMarkTestApp(t)
	app.messagepane.SetMessages([]messages.MessageItem{{TS: "P1", ThreadTS: "P1", Text: "parent"}})
	app.threadPanel.SetThread(
		messages.MessageItem{TS: "P1", ThreadTS: "P1", Text: "parent"},
		[]messages.MessageItem{
			{TS: "R1", ThreadTS: "P1", UserName: "carol", Text: "a reply"},
			{TS: "R2", ThreadTS: "P1", Text: "later"},
		},
		"C1", "P1")
	app.focusedPanel = PanelThread
	app.threadPanel.SelectByIndex(0) // reading reply R1

	if cmd := pressMarkChord(app, 'b'); cmd != nil {
		t.Fatalf("marking returned a cmd: %v", cmd)
	}

	m, ok, _ := app.marks.Load("T1", "b")
	if !ok {
		t.Fatal("mark b not recorded")
	}
	if m.ChannelID != "C1" || m.MessageTS != "R1" || m.ThreadTS != "P1" {
		t.Fatalf("mark location = %+v, want C1 / reply R1 / thread P1", m)
	}
	if m.AuthorName != "carol" || m.Excerpt != "a reply" {
		t.Fatalf("mark snapshot = %+v, want carol / a reply", m)
	}
}

func TestSetMark_OverwriteReplaces(t *testing.T) {
	app := setMarkTestApp(t)
	app.messagepane.SetMessages([]messages.MessageItem{
		{TS: "1.0", Text: "first"},
		{TS: "2.0", Text: "second"},
	})
	app.messagepane.SelectByTS("1.0")
	pressMarkChord(app, 'a')

	app.messagepane.SelectByTS("2.0")
	pressMarkChord(app, 'a')

	m, ok, _ := app.marks.Load("T1", "a")
	if !ok || m.MessageTS != "2.0" {
		t.Fatalf("mark after overwrite = %+v ok=%v, want 2.0", m, ok)
	}
	if marks := mustListMarks(t, app.marks, "T1"); len(marks) != 1 {
		t.Fatalf("list after overwrite = %+v, want exactly one entry", marks)
	}
}

func TestSetMark_NonLetterCancelsSilently(t *testing.T) {
	for _, tc := range []struct {
		name string
		msg  tea.KeyPressMsg
	}{
		{"digit", tea.KeyPressMsg{Code: '5', Text: "5"}},
		{"escape", tea.KeyPressMsg{Code: tea.KeyEscape}},
		{"slash", tea.KeyPressMsg{Code: '/', Text: "/"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := setMarkTestApp(t)
			app.messagepane.SetMessages([]messages.MessageItem{{TS: "1.0", Text: "hello"}})
			app.messagepane.SelectByTS("1.0")

			app.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
			if _, cmd := app.Update(tc.msg); cmd != nil {
				t.Fatalf("cancel produced a cmd: %v", cmd)
			}
			if app.pendingMark {
				t.Fatal("pendingMark must be cleared by the cancel")
			}
			if marks := mustListMarks(t, app.marks, "T1"); len(marks) != 0 {
				t.Fatalf("cancel recorded marks: %+v", marks)
			}
		})
	}
}

func TestSetMark_NoSelectionToastsAndRecordsNothing(t *testing.T) {
	app := setMarkTestApp(t) // no messages loaded

	app.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	_, cmd := app.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	if cmd == nil {
		t.Fatal("expected a toast cmd for the no-selection decline")
	}
	if !strings.Contains(app.statusbar.View(80), "No message selected") {
		t.Fatalf("expected no-selection toast, got %q", app.statusbar.View(80))
	}
	if _, ok, _ := app.marks.Load("T1", "a"); ok {
		t.Fatal("no-selection must not record a mark")
	}
}

func TestSetMark_FailedPersistToasts(t *testing.T) {
	app := setMarkTestApp(t)
	app.messagepane.SetMessages([]messages.MessageItem{{TS: "1.0", UserName: "alice", Text: "hello"}})
	app.messagepane.SelectByTS("1.0")
	app.SetMarksPersistStore(NewMarksPersistStore(MarksPersistStoreFuncs{
		Upsert: func(teamID, letter string, m Mark) error {
			return errors.New("disk full")
		},
	}))

	// Uppercase: no session copy, so a lost write means the mark does
	// not exist — the failure must be visible, not silently swallowed.
	app.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	_, cmd := app.Update(tea.KeyPressMsg{Code: 'A', Text: "A"})
	if cmd == nil {
		t.Fatal("expected a toast cmd for the failed persist")
	}
	if !strings.Contains(app.statusbar.View(80), "Failed to save mark") {
		t.Fatalf("expected persist-failure toast, got %q", app.statusbar.View(80))
	}
	if _, ok, _ := app.marks.Load("T1", "A"); ok {
		t.Fatal("the failed uppercase mark must not exist")
	}
}

// Under persist_all the user has explicitly asked lowercase marks to
// survive a restart, so a failed write there is not harmless: the mark
// works this session and silently disappears at the next start. Report
// it, unlike the default case where lowercase is session-only by design.
func TestSetMark_FailedPersistUnderPersistAllToasts(t *testing.T) {
	app := setMarkTestApp(t)
	app.messagepane.SetMessages([]messages.MessageItem{{TS: "1.0", UserName: "alice", Text: "hello"}})
	app.messagepane.SelectByTS("1.0")
	app.SetMarksPersistStore(NewMarksPersistStore(MarksPersistStoreFuncs{
		Upsert: func(teamID, letter string, m Mark) error {
			return errors.New("disk full")
		},
	}))
	app.SetMarksPersistAll(true)

	app.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	_, cmd := app.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	if cmd == nil {
		t.Fatal("expected a toast cmd for the failed lowercase persist under persist_all")
	}
	if !strings.Contains(app.statusbar.View(80), "Failed to save mark") {
		t.Fatalf("expected persist-failure toast, got %q", app.statusbar.View(80))
	}
	// The session copy still exists — the mark works for this session,
	// it just will not survive the restart the user asked for.
	if _, ok, _ := app.marks.Load("T1", "a"); !ok {
		t.Fatal("the lowercase mark should still be usable this session")
	}
}

// Without persist_all a lowercase mark is session-only by design, so a
// persist failure is not reachable and nothing is reported.
func TestSetMark_LowercaseWithoutPersistAllIsSilent(t *testing.T) {
	app := setMarkTestApp(t)
	app.messagepane.SetMessages([]messages.MessageItem{{TS: "1.0", UserName: "alice", Text: "hello"}})
	app.messagepane.SelectByTS("1.0")
	app.SetMarksPersistStore(NewMarksPersistStore(MarksPersistStoreFuncs{
		Upsert: func(teamID, letter string, m Mark) error {
			return errors.New("disk full")
		},
	}))

	app.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	app.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	if strings.Contains(app.statusbar.View(80), "Failed to save mark") {
		t.Fatal("a session-only lowercase mark must not report a persist failure")
	}
	if _, ok, _ := app.marks.Load("T1", "a"); !ok {
		t.Fatal("the lowercase mark should exist in the session tier")
	}
}

// A pending m chord must not survive a mode change.
//
// Ctrl+C is intercepted in handleKey BEFORE mode dispatch, so it never
// reaches handleMarkChord to be cancelled there. Left armed, the next
// letter key in normal mode is swallowed as a mark name instead of
// doing its own job — the same hazard the pendingWinCmd disarm in
// SetMode exists to prevent.
func TestSetMark_ModeChangeDisarmsPendingChord(t *testing.T) {
	app := setMarkTestApp(t)
	app.messagepane.SetMessages([]messages.MessageItem{{TS: "1.0", Text: "hello"}})
	app.messagepane.SelectByTS("1.0")

	// Arm the chord.
	app.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	if !app.pendingMark {
		t.Fatal("pressing m should arm the mark chord")
	}

	// A global intercept changes mode without the chord seeing a key.
	app.SetMode(ModeConfirm)
	if app.pendingMark {
		t.Fatal("a mode change must disarm the pending mark chord")
	}

	// Back in normal mode, a letter must do its own job, not name a mark.
	app.SetMode(ModeNormal)
	app.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	if _, ok, _ := app.marks.Load("T1", "j"); ok {
		t.Fatal("j was swallowed as a mark letter after the mode change")
	}
}

// A mark set on a thread reply must record the THREAD's channel, not
// whatever activeChannelID happens to be. In the Threads view the panel
// shows a thread from any channel while activeChannelID still names the
// last channel opened, so recording the active channel stored a thread
// ts against a channel that has no such thread — jumping then opened an
// empty panel reading "0 replies".
func TestSetMark_ThreadReplyRecordsTheThreadsOwnChannel(t *testing.T) {
	app := setMarkTestApp(t)
	app.activeChannelID = "C1" // last channel opened
	app.threadPanel.SetThread(
		messages.MessageItem{TS: "P1", ThreadTS: "P1", Text: "parent"},
		[]messages.MessageItem{{TS: "R1", ThreadTS: "P1", Text: "reply", UserName: "alice"}},
		"C-OTHER", // the thread belongs to a different channel
		"P1")
	app.focusedPanel = PanelThread
	app.threadPanel.SelectByIndex(1)

	app.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	app.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})

	m, ok, _ := app.marks.Load("T1", "a")
	if !ok {
		t.Fatal("mark a should exist")
	}
	if string(m.ChannelID) != "C-OTHER" {
		t.Errorf("ChannelID = %q, want C-OTHER (the thread's channel, not the active one)", m.ChannelID)
	}
	if string(m.ThreadTS) != "P1" || string(m.MessageTS) != "R1" {
		t.Errorf("thread/reply = %q/%q, want P1/R1", m.ThreadTS, m.MessageTS)
	}
}

// In the Threads view the focused list is the threads list, and the
// messages pane behind it still holds the last channel. A mark must
// name the selected thread, not a hidden channel message.
func TestSetMark_ThreadsViewMarksSelectedThread(t *testing.T) {
	app := setMarkTestApp(t)
	app.messagepane.SetMessages([]messages.MessageItem{{TS: "1.0", UserName: "alice", Text: "hidden channel message"}})
	app.threadsView.SetSummaries([]core.ThreadSummary{{
		ChannelID:   "C2",
		ChannelName: "design",
		ThreadTS:    "5.0",
		ParentText:  "thread parent",
	}})
	app.view = ViewThreads
	app.focusedPanel = PanelMessages

	if cmd := pressMarkChord(app, 'a'); cmd != nil {
		t.Fatalf("setting the mark toasted %q", statusbarText(app))
	}
	m, ok, _ := app.marks.Load("T1", "a")
	if !ok {
		t.Fatal("no mark recorded")
	}
	want := Location{TeamID: "T1", ChannelID: "C2", MessageTS: "5.0", ThreadTS: "5.0"}
	if m.Location != want {
		t.Fatalf("mark = %+v, want the selected thread %+v", m.Location, want)
	}
	if m.Excerpt != "thread parent" {
		t.Errorf("excerpt = %q, want the thread parent's text", m.Excerpt)
	}
}

// The Activity view has no message selection of its own; the messages
// pane behind it is hidden, so nothing may be marked from it.
func TestSetMark_ActivityViewRefuses(t *testing.T) {
	app := setMarkTestApp(t)
	app.messagepane.SetMessages([]messages.MessageItem{{TS: "1.0", Text: "hidden channel message"}})
	app.view = ViewActivity
	app.focusedPanel = PanelMessages

	pressMarkChord(app, 'a')
	if _, ok, _ := app.marks.Load("T1", "a"); ok {
		t.Fatal("a hidden channel message was marked from the Activity view")
	}
	if got := statusbarText(app); !strings.Contains(got, "No message selected") {
		t.Errorf("status bar = %q, want the no-selection toast", got)
	}
}

func sidebarMarkTestApp(t *testing.T) *App {
	t.Helper()
	app := setMarkTestApp(t)
	app.messagepane.SetMessages([]messages.MessageItem{{TS: "1.0", UserName: "bob", Text: "in C1"}})
	app.messagepane.SelectByTS("1.0")
	app.sidebar.SetItems([]sidebar.ChannelItem{
		{ID: "C1", Name: "general", Type: "channel"},
		{ID: "D9", Name: "alice", Type: "dm"},
	})
	app.sidebar.SelectByID("D9")
	app.focusedPanel = PanelSidebar
	return app
}

func TestSetMark_SidebarRecordsChannelMark(t *testing.T) {
	app := sidebarMarkTestApp(t)

	if cmd := pressMarkChord(app, 'a'); cmd != nil {
		t.Fatalf("marking returned a cmd: %v", cmd)
	}

	m, ok, _ := app.marks.Load("T1", "a")
	if !ok {
		t.Fatal("mark a not recorded")
	}
	if m.ChannelID != "D9" || m.MessageTS != "" || m.ThreadTS != "" {
		t.Fatalf("mark location = %+v, want channel-only D9", m.Location)
	}
	if m.ChannelName != "alice" || m.ChannelType != "dm" || m.AuthorName != "" || m.Excerpt != "" {
		t.Fatalf("mark snapshot = %+v, want alice / dm with no preview", m)
	}
}

func TestSetMark_SidebarUppercasePersists(t *testing.T) {
	app := sidebarMarkTestApp(t)
	persist := marksPersistForTest(t)
	app.SetMarksPersistStore(persist)

	if cmd := pressMarkChord(app, 'A'); cmd != nil {
		t.Fatalf("marking returned a cmd: %v", cmd)
	}

	restarted := newMarksStore()
	restarted.persist = persist
	m, ok, err := restarted.Load("T1", "A")
	if err != nil || !ok {
		t.Fatalf("Load after restart: ok=%v err=%v", ok, err)
	}
	if m.ChannelID != "D9" || m.MessageTS != "" || m.ChannelType != "dm" {
		t.Fatalf("persisted mark = %+v, want channel-only D9 dm", m)
	}
}

func TestSetMark_SidebarNonConversationToasts(t *testing.T) {
	app := sidebarMarkTestApp(t)
	// Walk up off the conversations onto the Threads row at the top.
	for i := 0; i < 10 && app.sidebar.SelectedID() != ""; i++ {
		app.sidebar.MoveUp()
	}

	if cmd := pressMarkChord(app, 'a'); cmd == nil {
		t.Fatal("expected a toast cmd")
	}
	if !strings.Contains(app.statusbar.View(80), "No conversation selected to mark") {
		t.Fatalf("expected no-conversation toast, got %q", app.statusbar.View(80))
	}
	if _, ok, _ := app.marks.Load("T1", "a"); ok {
		t.Fatal("a non-conversation sidebar row must not record a mark")
	}
}

func TestSetMark_MessageMarkRecordsChannelType(t *testing.T) {
	app := setMarkTestApp(t)
	app.setChannelLookupFuncForTest(func(channelID ids.ChannelID) (string, string, bool) {
		return "alice", "dm", true
	})
	app.messagepane.SetMessages([]messages.MessageItem{{TS: "1.0", UserName: "alice", Text: "hi"}})
	app.messagepane.SelectByTS("1.0")

	pressMarkChord(app, 'a')

	m, ok, _ := app.marks.Load("T1", "a")
	if !ok || m.MessageTS != "1.0" || m.ChannelType != "dm" {
		t.Fatalf("mark = %+v ok=%v, want message 1.0 with type dm", m, ok)
	}
}
