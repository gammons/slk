package ui

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/sidebar"
)

const scheduleTimeArg = "2030-01-02T03:04:05+07:00"

func scheduleTestApp(t *testing.T, opts ...testOpt) *App {
	t.Helper()
	a := newTestApp(t, append([]testOpt{withSize(160, 38), withActiveTeam("T1"), withActiveChannel("C1")}, opts...)...)
	a.focusedPanel = PanelMessages
	a.compose.SetDraftContext("T1", "C1", "")
	a.now = func() time.Time { return time.Unix(1893456000, 0).UTC() }
	oldTick := toastTick
	toastTick = func(time.Duration, func(time.Time) tea.Msg) tea.Cmd { return nil }
	t.Cleanup(func() { toastTick = oldTick })
	return a
}

func submitSchedulePrompt(a *App, line string) tea.Cmd {
	a.Update(keyPress(':'))
	for _, r := range line {
		a.Update(keyPress(r))
	}
	_, cmd := a.Update(keyCode(tea.KeyEnter))
	return cmd
}

func TestSchedulePromptUsageAndSyncGate(t *testing.T) {
	a := scheduleTestApp(t)
	a.compose.SetValue("hello")
	for _, line := range []string{"schedule", "schedule " + scheduleTimeArg} {
		if cmd := submitSchedulePrompt(a, line); cmd != nil || !toastShows(a, "Draft sync is off ([compose] sync_drafts)") {
			t.Errorf("%q: sync off toast = %q", line, statusbarText(a))
		}
	}
	a.setDraftServiceForTest(core.DraftServiceFuncs{})
	for _, line := range []string{
		"schedule nope", "schedule 2030-01-02T03:04:05", "schedule 2030-01-02T3:04:05Z",
		"schedule 2030-01-02T03:04:05+24:00", "schedule 2030-01-02T03:04:05+00:60",
		"schedule 2030-01-02T03:04:05.001Z", "schedule 2030-01-02T03:04:05,0Z",
		"schedule 2030-01-01T00:00:00Z", "schedule 2029-12-31T23:59:59Z", "schedule " + scheduleTimeArg + " extra",
	} {
		submitSchedulePrompt(a, line)
		if !strings.Contains(statusbarText(a), "Usage: :schedule <RFC3339 time>") {
			t.Errorf("%q: toast = %q", line, statusbarText(a))
		}
	}
	if a.compose.Value() != "hello" {
		t.Errorf("refused command changed draft to %q", a.compose.Value())
	}
}

func TestSchedulePromptPublishesAndRefreshesDrafts(t *testing.T) {
	a := scheduleTestApp(t)
	wantKey := core.DraftKey{TeamID: "T1", ChannelID: "C1"}
	at := time.Unix(1893528245, 0)
	dr := core.Draft{ID: "DrScheduled", Key: wantKey, Text: "hello", Scheduled: at, Saved: true}
	remote := core.Draft{ID: "DrSlackUI", Key: wantKey, Text: "Slack-created schedule", Scheduled: at, Saved: true}
	calls := 0
	var loads []string
	a.setDraftServiceForTest(core.DraftServiceFuncs{
		Schedule: func(key core.DraftKey, text string, when time.Time, broadcast bool) (core.Draft, error) {
			calls++
			if key != wantKey || text != "hello" || when.Unix() != 1893528245 || broadcast {
				t.Errorf("schedule = %+v, %q, %v, %t", key, text, when, broadcast)
			}
			return dr, nil
		},
		Load: func(team string) ([]core.Draft, error) {
			loads = append(loads, team)
			if calls == 0 {
				return []core.Draft{{ID: "DrAutosave", Key: wantKey, Text: "hello"}}, nil
			}
			return []core.Draft{dr, remote}, nil
		},
	})
	a.SetComposeVimMode(true)
	_, oldLoad := a.Update(DraftsStaleMsg{TeamID: "T1"})
	oldSnapshot := oldLoad()
	a.Update(keyPress('i'))
	for _, r := range "hello" {
		a.Update(keyPress(r))
	}
	a.Update(keyCode(tea.KeyEscape))
	a.Update(keyCode(tea.KeyEscape))
	cmd := submitSchedulePrompt(a, "schedule "+scheduleTimeArg)
	if cmd == nil || calls != 0 || toastShows(a, "Scheduled for") {
		t.Fatal("should queue exactly one async request, without reporting success yet")
	}
	a.Update(keyPress('i'))
	a.Update(keyCode(tea.KeyEscape)) // wait for the response in compose Vim normal mode
	_, refresh := a.Update(cmd())
	if calls != 1 || a.compose.Value() != "" || !toastShows(a, "Scheduled for "+at.Local().Format("Jan 2 3:04 PM MST")) {
		t.Fatalf("schedule calls %d, draft %q, status %q", calls, a.compose.Value(), statusbarText(a))
	}
	a.Update(keyPress('u'))
	if a.compose.Value() != "" {
		t.Fatal("composer undo revived the scheduled text")
	}
	a.Update(keyCode(tea.KeyEscape))
	a.Update(oldSnapshot)
	if a.compose.Value() != "" {
		t.Fatal("an older list restored text after scheduling cleared it")
	}
	dialogLoad := submitSchedulePrompt(a, "drafts")
	if v := a.draftList.View(a.width, a.height); !strings.Contains(v, "hello") || !strings.Contains(v, "scheduled") {
		t.Errorf("confirmed row not in Drafts before refresh: %q", v)
	}
	for _, load := range []tea.Cmd{refresh, dialogLoad} {
		if load == nil {
			t.Fatal("expected draft list load")
		}
		a.Update(load())
	}
	if v := a.draftList.View(a.width, a.height); !strings.Contains(v, "Slack-created schedule") || strings.Count(v, "hello") != 1 {
		t.Errorf("Drafts after refresh = %q", v)
	}
	if !slices.Equal(loads, []string{"T1", "T1", "T1"}) {
		t.Errorf("refreshes = %v, want the initial T1 request and two refreshes", loads)
	}
}

func TestScheduleThreadUsesItsParentAndBlocksEnterUntilResult(t *testing.T) {
	a := scheduleTestApp(t)
	openThreadOnScreen(a)
	a.threadPanel.SetThread(messages.MessageItem{TS: "10.5"}, nil, "C2", "10.5")
	a.threadCompose.SetDraftContext("T1", "C2", "10.5")
	a.focusedPanel = PanelThread
	a.compose.SetValue("channel draft")
	a.SetUserNames(map[string]string{"U1234": "Ada"})
	a.threadCompose.SetValue("hello @Ada")
	a.Update(keyPress('i'))
	a.Update(keyMod('o', tea.ModCtrl))
	a.Update(keyCode(tea.KeyEscape))
	calls := 0
	a.setDraftServiceForTest(core.DraftServiceFuncs{Schedule: func(k core.DraftKey, text string, when time.Time, broadcast bool) (core.Draft, error) {
		calls++
		if k != (core.DraftKey{TeamID: "T1", ChannelID: "C2", ThreadTS: "10.5"}) || text != "hello <@U1234>" || when.Unix() != 1893528245 || !broadcast {
			t.Errorf("thread schedule = %+v, %q, broadcast=%t", k, text, broadcast)
		}
		return core.Draft{ID: "DrThread", Key: k, Text: text, Scheduled: when, Saved: true}, nil
	}})
	cmd := submitSchedulePrompt(a, "schedule 2030-01-01T20:04:05Z")
	if cmd == nil {
		t.Fatal("expected thread scheduling request")
	}
	if duplicate := submitSchedulePrompt(a, "schedule "+scheduleTimeArg); duplicate != nil || !toastShows(a, "Scheduling is already in progress") {
		t.Fatalf("did not refuse duplicate schedule: %q", statusbarText(a))
	}
	a.Update(keyPress('i'))
	_, enter := a.Update(keyCode(tea.KeyEnter))
	if enter != nil || !toastShows(a, "Scheduling is already in progress") || a.threadCompose.Value() != "hello @Ada" {
		t.Fatalf("pending thread Enter changed draft or sent a reply: %q", statusbarText(a))
	}
	a.Update(keyCode(tea.KeyEscape))
	a.focusedPanel = PanelMessages
	a.Update(keyPress('i'))
	_, enter = a.Update(keyCode(tea.KeyEnter))
	if enter == nil || enter() != (SendMessageMsg{ChannelID: "C1", Text: "channel draft"}) {
		t.Fatal("pending thread schedule blocked ordinary Enter in the channel slot")
	}
	a.Update(cmd())
	if calls != 1 || a.threadCompose.Value() != "" || !toastShows(a, "Scheduled for") {
		t.Fatalf("calls=%d, thread=%q, status=%q", calls, a.threadCompose.Value(), statusbarText(a))
	}
	a.focusedPanel = PanelThread
	a.Update(keyPress('i'))
	for _, r := range "thread only" {
		a.Update(keyPress(r))
	}
	_, enter = a.Update(keyCode(tea.KeyEnter))
	replies := deliveredMsgs[SendThreadReplyMsg](t, enter)
	if len(replies) != 1 || replies[0] != (SendThreadReplyMsg{ChannelID: "C2", ThreadTS: "10.5", Text: "thread only"}) {
		t.Fatalf("ordinary reply after a broadcast schedule = %+v, want thread-only", replies)
	}
}

func TestScheduleCompletionKeepsAnotherReplyBroadcast(t *testing.T) {
	for _, tt := range []struct {
		name, parent string
	}{
		{"newer draft", "10.5"},
		{"different thread", "15.5"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := scheduleTestApp(t)
			openThreadOnScreen(a)
			a.threadPanel.SetThread(messages.MessageItem{TS: "10.5"}, nil, "C2", "10.5")
			a.threadCompose.SetDraftContext("T1", "C2", "10.5")
			a.focusedPanel = PanelThread
			a.threadCompose.SetValue("first reply")
			a.setDraftServiceForTest(core.DraftServiceFuncs{Schedule: func(k core.DraftKey, text string, at time.Time, _ bool) (core.Draft, error) {
				return core.Draft{ID: "DrFirst", Key: k, Text: text, Scheduled: at, Saved: true}, nil
			}})
			cmd := submitSchedulePrompt(a, "schedule "+scheduleTimeArg)
			if cmd == nil {
				t.Fatal("expected scheduling request")
			}
			a.threadPanel.SetThread(messages.MessageItem{TS: tt.parent}, nil, "C2", tt.parent)
			a.threadCompose.SetDraftContext("T1", "C2", tt.parent)
			a.threadCompose.SetValue("another reply")
			a.Update(keyPress('i'))
			a.Update(keyMod('o', tea.ModCtrl))
			a.Update(cmd())
			_, enter := a.Update(keyCode(tea.KeyEnter))
			replies := deliveredMsgs[SendThreadReplyMsg](t, enter)
			if len(replies) != 1 || replies[0] != (SendThreadReplyMsg{ChannelID: "C2", ThreadTS: tt.parent, Text: "another reply", Broadcast: true}) {
				t.Fatalf("new reply after scheduling completed = %+v, want the explicitly broadcast reply", replies)
			}
		})
	}
}

func TestSchedulePendingEnterStillCompletesSlashPicker(t *testing.T) {
	a := scheduleTestApp(t)
	a.compose.SetValue("hello")
	a.setDraftServiceForTest(core.DraftServiceFuncs{})
	a.SetCommandService(core.NewCommandService(core.CommandServiceFuncs{List: func() []core.SlashCommand {
		return []core.SlashCommand{{Name: "/giphy", Desc: "Post a gif"}}
	}}))
	if cmd := submitSchedulePrompt(a, "schedule "+scheduleTimeArg); cmd == nil {
		t.Fatal("expected scheduling request")
	}
	a.Update(keyPress('i'))
	a.Update(keyMod('u', tea.ModCtrl))
	for _, k := range "/gi" {
		a.Update(keyPress(k))
	}
	a.Update(keyCode(tea.KeyEnter))
	if a.compose.Value() != "/giphy " || a.compose.IsCommandActive() {
		t.Fatalf("pending schedule intercepted picker completion: %q", a.compose.Value())
	}
}

func TestSchedulePromptRefusesNonTextOrHiddenComposer(t *testing.T) {
	for _, tt := range []struct {
		name  string
		setup func(*App)
	}{
		{"blank", func(a *App) { a.compose.SetValue(" \t ") }},
		{"Home", func(a *App) { a.view = ViewAppHome }},
		{"drafts list", func(a *App) { a.view = ViewDrafts }},
		{"activity list", func(a *App) { a.view = ViewActivity }},
		{"unfocused", func(a *App) { a.focusedPanel = PanelSidebar }},
		{"hidden thread", func(a *App) { a.focusedPanel = PanelThread }},
		{"read-only", func(a *App) { a.readOnlyChannels = map[string]bool{"C1": true} }},
		{"uploading", func(a *App) { a.compose.SetUploading(true) }},
		{"attachments", func(a *App) { a.compose.AddAttachment(core.PendingAttachment{Path: "file.txt"}) }},
		{"editing", func(a *App) { a.editing.Begin("C1", "10.5", PanelMessages, "other draft") }},
		{"external editor", func(a *App) { a.compose.SetEditingExternally(true) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := scheduleTestApp(t)
			a.compose.SetValue("draft text")
			a.setDraftServiceForTest(core.DraftServiceFuncs{})
			tt.setup(a)
			original := a.compose.Value()
			for _, line := range []string{"schedule", "schedule " + scheduleTimeArg} {
				if cmd := submitSchedulePrompt(a, line); cmd != nil ||
					!toastShows(a, "Scheduling needs a text draft for a sendable conversation") || a.compose.Value() != original {
					t.Fatalf("%q: draft %q, status %q, scheduling request? %v", line, a.compose.Value(), statusbarText(a), cmd != nil)
				}
			}
		})
	}
}

func TestScheduleResultRefusalOrAmbiguousFailureKeepsText(t *testing.T) {
	for _, tt := range []struct {
		err   error
		toast string
	}{
		{&core.DraftScheduleRefusedError{Code: "time_too_far"}, "time_too_far"},
		{errors.New("mismatched reply: raw Slack response body"), "Could not confirm scheduling; check Drafts before retrying"},
	} {
		t.Run(tt.toast, func(t *testing.T) {
			a := scheduleTestApp(t)
			a.compose.SetValue("hello")
			a.setDraftServiceForTest(core.DraftServiceFuncs{Schedule: func(core.DraftKey, string, time.Time, bool) (core.Draft, error) {
				return core.Draft{}, tt.err
			}})
			cmd := submitSchedulePrompt(a, "schedule "+scheduleTimeArg)
			if cmd == nil {
				t.Fatal("expected scheduling request")
			}
			a.Update(cmd())
			if a.compose.Value() != "hello" || !toastShows(a, tt.toast) || toastShows(a, "raw Slack response body") || toastShows(a, "Scheduled for") {
				t.Fatalf("draft %q, status %q", a.compose.Value(), statusbarText(a))
			}
			a.Update(keyPress('i'))
			_, enter := a.Update(keyCode(tea.KeyEnter))
			if enter == nil || enter() != (SendMessageMsg{ChannelID: "C1", Text: "hello"}) {
				t.Fatal("failure left Enter blocked")
			}
		})
	}
}

func TestScheduleCompletionClearsInactiveOriginWithoutTouchingNewWorkspace(t *testing.T) {
	a := scheduleTestApp(t)
	a.compose.SetValue("hello")
	var loads []string
	var scheduled core.Draft
	a.setDraftServiceForTest(core.DraftServiceFuncs{
		Schedule: func(k core.DraftKey, text string, at time.Time, _ bool) (core.Draft, error) {
			if k != (core.DraftKey{TeamID: "T1", ChannelID: "C1"}) {
				t.Errorf("schedule used destination %+v after workspace changed", k)
			}
			scheduled = core.Draft{ID: "DrOrigin", Key: k, Text: text, Scheduled: at, Saved: true}
			return scheduled, nil
		},
		Load: func(team string) ([]core.Draft, error) {
			loads = append(loads, team)
			if team == "T1" {
				return []core.Draft{scheduled}, nil
			}
			return nil, nil
		},
	})
	cmd := submitSchedulePrompt(a, "schedule "+scheduleTimeArg)
	if cmd == nil {
		t.Fatal("expected scheduling request")
	}
	a.compose.AddAttachment(core.PendingAttachment{Path: "after-submission.txt"})
	// Shared channels can have the same ID in both workspaces.
	_, switched := a.Update(WorkspaceSwitchedMsg{TeamID: "T2", Channels: []sidebar.ChannelItem{{ID: "C1", Name: "shared", Type: "channel"}}})
	for _, msg := range drainBatch(switched) {
		if msg != nil {
			a.Update(msg)
		}
	}
	a.compose.SetValue("hello")
	_, refresh := a.Update(cmd())
	if a.activeTeamID != "T2" || a.activeChannelID != "C1" || a.compose.Value() != "hello" {
		t.Fatalf("completion changed destination or draft: %s/%s %q", a.activeTeamID, a.activeChannelID, a.compose.Value())
	}
	if text, visible := a.compose.SlotText("T1", "C1", ""); text != "" || visible {
		t.Errorf("origin slot = %q (visible=%t), want cleared inactive", text, visible)
	}
	if refresh == nil {
		t.Fatal("expected refresh of originating workspace")
	}
	a.Update(refresh())
	submitSchedulePrompt(a, "drafts")
	if v := a.draftList.View(a.width, a.height); strings.Contains(v, "hello") {
		t.Errorf("T1's schedule leaked into T2's draft list: %q", v)
	}
	if !slices.Equal(loads, []string{"T2", "T1"}) {
		t.Errorf("loads = %v, want T2 switch then T1 schedule refresh", loads)
	}
	_, switched = a.Update(WorkspaceSwitchedMsg{TeamID: "T1", Channels: []sidebar.ChannelItem{{ID: "C1", Name: "shared", Type: "channel"}}})
	for _, msg := range drainBatch(switched) {
		if msg != nil {
			a.Update(msg)
		}
	}
	if files := a.compose.Attachments(); a.compose.Value() != "" || len(files) != 1 || files[0].Path != "after-submission.txt" {
		t.Errorf("origin draft after return: text=%q, files=%v", a.compose.Value(), files)
	}
}

func TestScheduleCompletionRespectsComposerChanges(t *testing.T) {
	for _, tt := range []struct {
		name     string
		change   func(*App)
		wantText string
		wantFile bool
		editing  bool
	}{
		{"new text", func(a *App) { a.compose.SetValue("new draft") }, "new draft", false, false},
		{"new file", func(a *App) { a.compose.AddAttachment(core.PendingAttachment{Path: "late.txt"}) }, "", true, false},
		{"stash for edit", func(a *App) { a.Update(keyPress('E')) }, "hello", false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := scheduleTestApp(t, withMessages(messages.MessageItem{TS: "1.0", UserID: "U1", Text: "hello"}))
			a.SetCurrentUserID("U1")
			a.messagepane.SelectByIndex(0)
			a.compose.SetValue("hello")
			a.setDraftServiceForTest(core.DraftServiceFuncs{Schedule: func(k core.DraftKey, text string, at time.Time, _ bool) (core.Draft, error) {
				return core.Draft{ID: "Dr1", Key: k, Text: text, Scheduled: at, Saved: true}, nil
			}})
			cmd := submitSchedulePrompt(a, "schedule "+scheduleTimeArg)
			if cmd == nil {
				t.Fatal("expected scheduling request")
			}
			// Channel Enter must be blocked before a send or attachment upload.
			a.Update(keyPress('i'))
			_, enter := a.Update(keyCode(tea.KeyEnter))
			if enter != nil || a.compose.Value() != "hello" {
				t.Fatal("channel Enter sent the pending draft")
			}
			a.Update(keyCode(tea.KeyEscape))
			tt.change(a)
			a.Update(cmd())
			if tt.editing {
				if !a.editing.IsActive() || a.compose.Value() != "hello" {
					t.Fatal("scheduling completion changed the active edit")
				}
				a.Update(keyCode(tea.KeyEscape))
			}
			if a.compose.Value() != tt.wantText || (len(a.compose.Attachments()) != 0) != tt.wantFile || !toastShows(a, "Scheduled for") {
				t.Errorf("draft=%q, files=%v, status=%q", a.compose.Value(), a.compose.Attachments(), statusbarText(a))
			}
		})
	}
}

func TestScheduleCompletionDiscardsSeparateAutosaveAfterInflightSave(t *testing.T) {
	a := scheduleTestApp(t)
	a.compose.SetValue("hello")
	key := core.DraftKey{TeamID: "T1", ChannelID: "C1"}
	var calls []string
	a.setDraftServiceForTest(core.DraftServiceFuncs{
		Schedule: func(k core.DraftKey, text string, at time.Time, _ bool) (core.Draft, error) {
			return core.Draft{ID: "DrScheduled", Key: k, Text: text, Scheduled: at, Saved: true}, nil
		},
		Save: func(k core.DraftKey, text string, _ time.Time, current func() bool) (core.DraftSaveResult, error) {
			if !current() {
				t.Fatal("schedule invalidated the pending autosave")
			}
			calls = append(calls, "save")
			return core.DraftSaveResult{Draft: core.Draft{ID: "DrAutosave", Key: k, Text: text}}, nil
		},
		Discard: func(k core.DraftKey) error {
			if k != key {
				t.Errorf("discarded slot %+v, want %+v", k, key)
			}
			calls = append(calls, "discard")
			return nil
		},
		Delete: func(_, id string) error {
			t.Errorf("schedule explicitly deleted %q", id)
			return nil
		},
	})
	a.Update(draftsLoadedMsg{teamID: "T1"})
	tick(t, a)
	saves := a.syncDrafts(a.now())
	if len(saves) != 1 {
		t.Fatalf("expected one in-flight autosave, got %d", len(saves))
	}
	cmd := submitSchedulePrompt(a, "schedule "+scheduleTimeArg)
	if cmd == nil {
		t.Fatal("expected scheduling request")
	}
	a.Update(cmd())
	tick(t, a)
	if len(calls) != 0 {
		t.Fatalf("cleaned up before the autosave arrived: %v", calls)
	}
	a.Update(saves[0]())
	tick(t, a)
	tick(t, a)
	if !slices.Equal(calls, []string{"save", "discard"}) {
		t.Errorf("autosave operations = %v, want save then discard once", calls)
	}
	submitSchedulePrompt(a, "drafts")
	if v := a.draftList.View(a.width, a.height); !strings.Contains(v, "scheduled") || strings.Count(v, "hello") != 1 {
		t.Errorf("cleanup lost the schedule or kept the autosave: %q", v)
	}
}
