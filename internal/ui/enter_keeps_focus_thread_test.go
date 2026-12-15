package ui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/ui/messages"
)

// TestEnterKeepsFocusOnMessageThread: with [sidebar] enter_keeps_focus,
// Enter on a channel message opens its thread but leaves focus on the
// messages pane, so j/k + Enter skims threads. It only does so when the
// thread is drawn beside the list: stacked, the thread must come to the
// front or the open would be invisible, and likewise full screen.
func TestEnterKeepsFocusOnMessageThread(t *testing.T) {
	for _, tc := range []struct {
		name  string
		keep  bool
		width int
		full  bool
		want  Panel
	}{
		{"default", false, 220, false, PanelThread},
		{"keep, side by side", true, 220, false, PanelMessages},
		{"keep, stacked", true, 100, false, PanelThread},
		{"keep, full screen", true, 220, true, PanelThread},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newTestApp(t, withSize(tc.width, 40), withActiveChannel("C1"), withMessages(
				messages.MessageItem{TS: "1.000000", UserID: "U1", UserName: "alice", Text: "one", ReplyCount: 2},
				messages.MessageItem{TS: "2.000000", UserID: "U1", UserName: "alice", Text: "two", ReplyCount: 1},
			))
			a.setThreadFetcherForTest(func(ids.ChannelID, ids.ThreadTS) core.Msg { return nil })
			a.SetEnterKeepsFocus(tc.keep)
			a.focusedPanel = PanelMessages
			a.fullscreen = tc.full
			a.messagepane.SelectByIndex(0)

			pressKey(t, a, keyCode(tea.KeyEnter))
			if !a.threadVisible || a.threadPanel.ThreadTS() != "1.000000" || a.focusedPanel != tc.want {
				t.Fatalf("enter: thread visible = %v, ts = %q, focus = %v; want 1.000000 open, focus %v",
					a.threadVisible, a.threadPanel.ThreadTS(), a.focusedPanel, tc.want)
			}
			if tc.want != PanelMessages {
				return
			}
			pressKey(t, a, keyPress('j'))
			pressKey(t, a, keyCode(tea.KeyEnter))
			if a.threadPanel.ThreadTS() != "2.000000" || a.focusedPanel != PanelMessages {
				t.Errorf("j, enter: ts = %q, focus = %v; want 2.000000 open, focus still on messages",
					a.threadPanel.ThreadTS(), a.focusedPanel)
			}
		})
	}
}
