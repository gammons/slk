package ui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/sidebar"
)

func schedulePickerTestApp(t *testing.T, zone, now string) *App {
	t.Helper()
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatal(err)
	}
	clock, err := time.Parse(time.RFC3339, now)
	if err != nil {
		t.Fatal(err)
	}
	a := scheduleTestApp(t, withSize(80, 24), withChannelService(core.ChannelServiceFuncs{
		Lookup: func(id ids.ChannelID) (string, string, bool) { return "general", "channel", id == "C1" },
	}))
	a.now = func() time.Time { return clock.In(loc) }
	a.Update(keyPress('i'))
	for _, r := range "draft text" {
		a.Update(keyPress(r))
	}
	a.Update(keyCode(tea.KeyEscape))
	return a
}

func TestScheduleHelpShowsBothPathsAt80Columns(t *testing.T) {
	a := newTestApp(t, withSize(80, 24))
	submitSchedulePrompt(a, "help")
	for _, r := range "/schedule" {
		a.Update(keyPress(r))
	}
	requireScheduleScreen(t, a, ":schedule [RFC3339]", "send time picker")
}

func scheduleScreen(a *App) string { return ansi.Strip(a.View().Content) }

func requireScheduleScreen(t *testing.T, a *App, parts ...string) {
	t.Helper()
	screen := scheduleScreen(a)
	for _, part := range parts {
		if !strings.Contains(screen, part) {
			t.Fatalf("schedule screen missing %q:\n%s", part, screen)
		}
	}
}

func TestSchedulePickerPresetsUseLocalTime(t *testing.T) {
	for _, tt := range []struct {
		name, date, zone, utc string
		keys                  []tea.KeyMsg
	}{
		{"tomorrow", "Mar 5 2030 9:00:00 AM", "EST (UTC-05:00)", "2030-03-05T14:00:00Z", nil},
		{"in 30 minutes", "Mar 5 2030 12:15:15 AM", "EST (UTC-05:00)", "2030-03-05T05:15:15Z", []tea.KeyMsg{keyPress('j')}},
		{"strict next Monday", "Mar 11 2030 9:00:00 AM", "EDT (UTC-04:00)", "2030-03-11T13:00:00Z", []tea.KeyMsg{keyCode(tea.KeyDown), keyPress('j'), keyCode(tea.KeyDown), keyPress('k')}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := schedulePickerTestApp(t, "America/New_York", "2030-03-05T04:45:15Z")
			calls := 0
			a.setDraftServiceForTest(core.DraftServiceFuncs{Schedule: func(k core.DraftKey, text string, at time.Time, broadcast bool) (core.Draft, error) {
				calls++
				if k != (core.DraftKey{TeamID: "T1", ChannelID: "C1"}) || text != "draft text" || at.UTC().Format(time.RFC3339) != tt.utc || broadcast {
					t.Fatalf("scheduled %+v %q at %v (broadcast=%v), want %s", k, text, at, broadcast, tt.utc)
				}
				return core.Draft{ID: "Dr1", Key: k, Text: text, Scheduled: at, Saved: true}, nil
			}})
			if cmd := submitSchedulePrompt(a, "schedule"); cmd != nil || calls != 0 {
				t.Fatal("opening the picker queued a request")
			}
			requireScheduleScreen(t, a, "Schedule message", "Tomorrow at 9:00 AM", "In 30 minutes", "Next Monday at 9:00 AM", "Custom date and time…", "#general")
			for _, key := range tt.keys {
				a.Update(key)
			}
			requireScheduleScreen(t, a, tt.date, tt.zone)
			_, cmd := a.Update(keyCode(tea.KeyEnter))
			if cmd == nil || calls != 0 || a.compose.Value() != "draft text" || strings.Contains(scheduleScreen(a), "Schedule message") {
				t.Fatal("Enter must close the picker and queue exactly one async request without clearing the draft yet")
			}
			a.Update(cmd())
			if calls != 1 || a.compose.Value() != "" || !toastShows(a, "Scheduled for") {
				t.Fatalf("calls=%d, draft=%q, status=%q", calls, a.compose.Value(), statusbarText(a))
			}
		})
	}
}

func TestSchedulePickerFollowsTimestampLayout(t *testing.T) {
	t.Cleanup(func() { messages.SetDateTokenTimeLayout("3:04 PM") })
	for _, tt := range []struct {
		layout, tomorrow, monday, date string
	}{
		{"15:04 MST", "09:00 EST", "09:00 EDT", "Mar 5 2030 00:15:15"},
		{"3.04.05 PM", "9.00.00 AM", "9.00.00 AM", "Mar 5 2030 12.15.15 AM"},
	} {
		t.Run(tt.layout, func(t *testing.T) {
			messages.SetDateTokenTimeLayout(tt.layout)
			a := schedulePickerTestApp(t, "America/New_York", "2030-03-05T04:45:15Z")
			a.setDraftServiceForTest(core.DraftServiceFuncs{})
			submitSchedulePrompt(a, "schedule")
			requireScheduleScreen(t, a, "Tomorrow at "+tt.tomorrow, "Next Monday at "+tt.monday)
			a.Update(keyPress('j'))
			requireScheduleScreen(t, a, "When: Tue, "+tt.date, "EST (UTC-05:00)")
			if strings.Contains(scheduleScreen(a), "EST EST") {
				t.Fatal("preview repeated the configured zone")
			}
		})
	}
}

func TestSchedulePickerNarrowPreviewKeepsExactTimeAndZone(t *testing.T) {
	t.Cleanup(func() { messages.SetDateTokenTimeLayout("3:04 PM") })
	for _, tt := range []struct {
		name, layout, input, preview, utc string
	}{
		{"preset 12h", "3:04 PM", "", "2030-01-03 9:00:00 AM UTC+05:45", "2030-01-03T03:15:00Z"},
		{"custom 24h", "15:04", "2030-01-04 17:26", "2030-01-04 17:26:00 UTC+05:45", "2030-01-04T11:41:00Z"},
		{"custom with zone", "15:04 MST", "2030-01-04 17:26", "2030-01-04 17:26:00 UTC+05:45", "2030-01-04T11:41:00Z"},
		{"custom with seconds", "03.04.05 PM", "2030-01-04 17:26", "2030-01-04 05.26.00 PM UTC+05:45", "2030-01-04T11:41:00Z"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			messages.SetDateTokenTimeLayout(tt.layout)
			a := schedulePickerTestApp(t, "Asia/Kathmandu", "2030-01-02T00:00:00Z")
			a.Update(tea.WindowSizeMsg{Width: 40, Height: 20})
			a.setDraftServiceForTest(core.DraftServiceFuncs{Schedule: func(k core.DraftKey, text string, at time.Time, _ bool) (core.Draft, error) {
				if got := at.UTC().Format(time.RFC3339); got != tt.utc {
					t.Fatalf("queued %s, want %s", got, tt.utc)
				}
				return core.Draft{ID: "Dr1", Key: k, Text: text, Scheduled: at}, nil
			}})
			if tt.input != "" {
				openCustomSchedule(t, a, tt.input)
				if _, cmd := a.Update(keyCode(tea.KeyEnter)); cmd != nil {
					t.Fatal("custom preview queued a request")
				}
			} else {
				submitSchedulePrompt(a, "schedule")
			}
			requireScheduleScreen(t, a, tt.preview, "To: #general", "Enter Schedule")
			_, cmd := a.Update(keyCode(tea.KeyEnter))
			if cmd == nil {
				t.Fatal("confirmation did not queue a request")
			}
			a.Update(cmd())
		})
	}
}

func TestSchedulePickerClickSelectsAndEscapeCancels(t *testing.T) {
	a := schedulePickerTestApp(t, "UTC", "2030-01-01T10:00:00Z")
	a.setDraftServiceForTest(core.DraftServiceFuncs{})
	submitSchedulePrompt(a, "schedule")
	requireScheduleScreen(t, a, "In 30 minutes", "Jan 2 2030 9:00:00 AM")
	for y, row := range strings.Split(scheduleScreen(a), "\n") {
		if strings.Contains(row, "In 30 minutes") {
			if _, cmd := a.Update(tea.MouseClickMsg{X: 40, Y: y, Button: tea.MouseLeft}); cmd != nil {
				t.Fatal("click dispatched a scheduling request")
			}
			break
		}
	}
	requireScheduleScreen(t, a, "Schedule message", "Jan 1 2030 10:30:00 AM")
	if _, cmd := a.Update(keyCode(tea.KeyEscape)); cmd != nil || a.mode != ModeNormal || a.compose.Value() != "draft text" || strings.Contains(scheduleScreen(a), "Schedule message") {
		t.Fatal("Esc must close without dispatching or changing the draft")
	}
}

func openCustomSchedule(t *testing.T, a *App, input string) {
	t.Helper()
	submitSchedulePrompt(a, "schedule")
	for range 3 {
		a.Update(keyPress('j'))
	}
	if _, cmd := a.Update(keyCode(tea.KeyEnter)); cmd != nil {
		t.Fatal("opening custom input dispatched a request")
	}
	requireScheduleScreen(t, a, "YYYY-MM-DD HH:MM")
	for _, r := range input {
		a.Update(keyPress(r))
	}
}

func TestSchedulePickerCustomRejectsInvalidPastGapAndFold(t *testing.T) {
	for _, tt := range []struct{ input, zone, want string }{
		{"2030-03-11 9:45", "America/New_York", "YYYY-MM-DD HH:MM"},
		{"2030-01-01 09:00", "America/New_York", "future"},
		{"2030-03-10 02:15", "America/New_York", "does not exist"},
		{"2030-11-03 01:15", "America/New_York", "use :schedule <RFC3339 time> with an offset"},
		{"2030-04-07 01:45", "Australia/Lord_Howe", "use :schedule <RFC3339 time> with an offset"},
	} {
		t.Run(tt.input+tt.zone, func(t *testing.T) {
			a := schedulePickerTestApp(t, tt.zone, "2030-01-02T00:00:00Z")
			a.setDraftServiceForTest(core.DraftServiceFuncs{})
			openCustomSchedule(t, a, tt.input)
			if _, cmd := a.Update(keyCode(tea.KeyEnter)); cmd != nil || a.compose.Value() != "draft text" {
				t.Fatal("invalid time queued a request or changed the draft")
			}
			requireScheduleScreen(t, a, "Schedule message", tt.want)
			a.Update(keyCode(tea.KeyEscape))
			requireScheduleScreen(t, a, "Tomorrow at 9:00 AM")
			a.Update(keyCode(tea.KeyEscape))
			if a.mode != ModeNormal || a.compose.Value() != "draft text" {
				t.Fatal("cancelling custom input changed the draft or left the picker active")
			}
		})
	}
}

func TestSchedulePickerCustomPreviewsThenSubmitsExactInstant(t *testing.T) {
	a := schedulePickerTestApp(t, "America/New_York", "2030-03-09T12:00:00Z")
	a.setDraftServiceForTest(core.DraftServiceFuncs{Schedule: func(k core.DraftKey, text string, at time.Time, broadcast bool) (core.Draft, error) {
		if k != (core.DraftKey{TeamID: "T1", ChannelID: "C1"}) || text != "draft text" || at.UTC().Format(time.RFC3339) != "2030-03-10T07:15:00Z" || broadcast {
			t.Fatalf("scheduled %+v %q at %v (broadcast=%v)", k, text, at, broadcast)
		}
		return core.Draft{ID: "Dr1", Key: k, Text: text, Scheduled: at, Saved: true}, nil
	}})
	openCustomSchedule(t, a, "")
	a.Update(tea.PasteMsg{Content: "2030-03-10 03:15"})
	if _, cmd := a.Update(keyCode(tea.KeyEnter)); cmd != nil {
		t.Fatal("custom time dispatched before the confirmation")
	}
	requireScheduleScreen(t, a, "Mar 10 2030 3:15:00 AM EDT (UTC-04:00)", "#general", "Enter Schedule")
	_, cmd := a.Update(keyCode(tea.KeyEnter))
	if cmd == nil {
		t.Fatal("custom confirmation did not queue a request")
	}
	a.Update(cmd())
	if !toastShows(a, "Scheduled for") || a.compose.Value() != "" {
		t.Fatalf("schedule result: draft=%q, status=%q", a.compose.Value(), statusbarText(a))
	}
}

func TestSchedulePickerCustomDoesNotTruncatePasteIntoValidTime(t *testing.T) {
	a := schedulePickerTestApp(t, "UTC", "2030-01-01T10:00:00Z")
	a.setDraftServiceForTest(core.DraftServiceFuncs{})
	openCustomSchedule(t, a, "")
	a.Update(tea.PasteMsg{Content: "2030-01-02 12:00" + strings.Repeat("0", 128<<10)})
	for range 2 {
		if _, cmd := a.Update(keyCode(tea.KeyEnter)); cmd != nil {
			t.Fatal("oversized paste became a scheduling request")
		}
	}
	requireScheduleScreen(t, a, "too long")
}

func TestSchedulePickerThreadScopeAndBroadcast(t *testing.T) {
	for _, broadcast := range []bool{false, true} {
		t.Run(map[bool]string{false: "thread only", true: "also channel"}[broadcast], func(t *testing.T) {
			a := schedulePickerTestApp(t, "UTC", "2030-01-01T10:00:00Z")
			openThreadOnScreen(a)
			a.threadPanel.SetThread(messages.MessageItem{TS: "10.5"}, nil, "C2", "10.5")
			a.threadCompose.SetDraftContext("T1", "C2", "10.5")
			a.focusedPanel = PanelThread
			a.threadCompose.SetValue("reply")
			a.threadCompose.SetBroadcast(broadcast)
			a.setDraftServiceForTest(core.DraftServiceFuncs{Schedule: func(k core.DraftKey, text string, at time.Time, postedToChannel bool) (core.Draft, error) {
				if k != (core.DraftKey{TeamID: "T1", ChannelID: "C2", ThreadTS: "10.5"}) || text != "reply" || postedToChannel != broadcast {
					t.Fatalf("scheduled %+v %q (broadcast=%v)", k, text, postedToChannel)
				}
				return core.Draft{ID: "DrReply", Key: k, Text: text, Scheduled: at, Saved: true}, nil
			}})
			submitSchedulePrompt(a, "schedule")
			scope := "Thread only"
			if broadcast {
				scope = "Also posts to channel"
			}
			requireScheduleScreen(t, a, "C2", "10.5", scope)
			_, cmd := a.Update(keyCode(tea.KeyEnter))
			if cmd == nil {
				t.Fatal("thread preset did not queue a request")
			}
			a.Update(cmd())
			if a.threadCompose.Value() != "" || a.compose.Value() != "draft text" {
				t.Fatal("thread schedule cleared the channel draft or kept the scheduled reply")
			}
		})
	}
}

func TestSchedulePickerRechecksCurrentDraftBeforeSubmit(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(*App)
		want   string
	}{
		{"text", func(a *App) { a.compose.SetValue("newer draft") }, "Draft or destination changed"},
		{"slot", func(a *App) {
			a.activeChannelID = "C2"
			a.compose.SetDraftContext("T1", "C2", "")
			a.compose.SetValue("draft text")
		}, "Draft or destination changed"},
		{"attachment", func(a *App) { a.compose.AddAttachment(core.PendingAttachment{Path: "late.txt"}) }, "Scheduling needs a text draft"},
		{"upload", func(a *App) { a.threadCompose.SetUploading(true) }, "Scheduling needs a text draft"},
		{"edit", func(a *App) { a.editing.Begin("C1", "10.5", PanelMessages, "old edit") }, "Scheduling needs a text draft"},
		{"read-only", func(a *App) { a.readOnlyChannels = map[string]bool{"C1": true} }, "Scheduling needs a text draft"},
		{"pending", func(a *App) { a.drafts.scheduling[core.DraftKey{TeamID: "T1", ChannelID: "C1"}] = true }, "Scheduling is already in progress"},
		{"time elapsed", func(a *App) { a.now = func() time.Time { return time.Date(2030, 1, 2, 9, 0, 0, 0, time.UTC) } }, "future"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := schedulePickerTestApp(t, "UTC", "2030-01-01T10:00:00Z")
			a.setDraftServiceForTest(core.DraftServiceFuncs{})
			submitSchedulePrompt(a, "schedule")
			requireScheduleScreen(t, a, "Schedule message")
			tt.change(a)
			before := a.compose.Value()
			if _, cmd := a.Update(keyCode(tea.KeyEnter)); cmd != nil || a.compose.Value() != before {
				t.Fatal("stale picker submitted or altered a draft")
			}
			requireScheduleScreen(t, a, tt.want)
		})
	}
}

func TestSchedulePickerRejectsBroadcastChangeAfterPreview(t *testing.T) {
	a := schedulePickerTestApp(t, "UTC", "2030-01-01T10:00:00Z")
	openThreadOnScreen(a)
	a.threadPanel.SetThread(messages.MessageItem{TS: "10.5"}, nil, "C1", "10.5")
	a.threadCompose.SetDraftContext("T1", "C1", "10.5")
	a.focusedPanel = PanelThread
	a.threadCompose.SetValue("reply")
	a.setDraftServiceForTest(core.DraftServiceFuncs{})
	openCustomSchedule(t, a, "2030-01-02 12:00")
	a.Update(keyCode(tea.KeyEnter))
	requireScheduleScreen(t, a, "Thread only", "Enter Schedule")
	a.threadCompose.SetBroadcast(true)
	if _, cmd := a.Update(keyCode(tea.KeyEnter)); cmd != nil || a.threadCompose.Value() != "reply" {
		t.Fatal("stale broadcast confirmation submitted or changed the draft")
	}
	requireScheduleScreen(t, a, "Draft or destination changed")
}

func TestSchedulePickerIsDismissedByWorkspaceSwitchOrQuit(t *testing.T) {
	for _, tt := range []struct {
		name      string
		interrupt tea.Msg
	}{
		{"workspace switch", WorkspaceSwitchedMsg{TeamID: "T2", Channels: []sidebar.ChannelItem{{ID: "C1", Name: "general", Type: "channel"}}}},
		{"quit prompt", keyMod('c', tea.ModCtrl)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := schedulePickerTestApp(t, "UTC", "2030-01-01T10:00:00Z")
			a.setDraftServiceForTest(core.DraftServiceFuncs{})
			openCustomSchedule(t, a, "2030-01-02 12:00")
			a.Update(keyCode(tea.KeyEnter))
			requireScheduleScreen(t, a, "Enter Schedule")
			a.Update(tt.interrupt)
			if strings.Contains(scheduleScreen(a), "Schedule message") {
				t.Fatal("old picker still draws after interrupt")
			}
			if a.mode == ModeConfirm {
				a.Update(keyCode(tea.KeyEscape))
			}
			if _, cmd := a.Update(keyCode(tea.KeyEnter)); cmd != nil {
				t.Fatal("Enter after leaving the picker produced a command")
			}
			if text, _ := a.compose.SlotText("T1", "C1", ""); text != "draft text" {
				t.Fatalf("original draft = %q", text)
			}
		})
	}
}
