package ui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/ui/messages"
)

// browserApp is an App on C123 showing one message, focused and selected,
// whose browser opens are recorded and whose permalink lookups answer
// with url and err.
func browserApp(t *testing.T, url string, err error, msgs ...messages.MessageItem) (*App, *[]string, *int) {
	t.Helper()
	if len(msgs) == 0 {
		msgs = []messages.MessageItem{{TS: "1700000001.000200", UserID: "U1", UserName: "alice", Text: "pick one"}}
	}
	a := newTestApp(t, withMessages(msgs...), withActiveChannel("C123"))
	a.focusedPanel = PanelMessages
	opened := &[]string{}
	a.browserOpener = func(u string) tea.Cmd {
		*opened = append(*opened, u)
		return nil
	}
	lookups := new(int)
	a.setPermalinkFetcherForTest(func(context.Context, ids.ChannelID, ids.MessageTS, ids.ThreadTS) (string, error) {
		*lookups++
		return url, err
	})
	return a, opened, lookups
}

func TestOpenInBrowser_OpensSelectedMessagePermalink(t *testing.T) {
	// A permalink of the active workspace: o would navigate to it in slk,
	// B must hand it to the browser.
	const link = "https://example.slack.com/archives/C123/p1700000001000200"
	a, opened, _ := browserApp(t, link, nil)
	var copied string
	a.SetClipboardWriter(func(text string) tea.Cmd { copied = text; return nil })

	pressKey(t, a, keyPress('B'))

	if len(*opened) != 1 || (*opened)[0] != link {
		t.Fatalf("opened = %q, want [%q]", *opened, link)
	}
	if copied != "" {
		t.Errorf("B wrote %q to the clipboard; only Y copies", copied)
	}
}

func TestOpenInBrowser_ThreadReplyKeepsItsThread(t *testing.T) {
	a, opened, _ := browserApp(t, "", nil)
	parent := messages.MessageItem{TS: "1700000000.000100"}
	replies := []messages.MessageItem{
		{TS: "1700000000.000100", UserName: "alice", Text: "parent"},
		{TS: "1700000050.000400", UserName: "bob", Text: "reply"},
	}
	a.threadPanel.SetThread(parent, replies, "C999", "1700000000.000100")
	a.threadVisible = true
	a.focusedPanel = PanelThread
	a.threadPanel.MoveDown()
	if sel := a.threadPanel.SelectedReply(); sel == nil || sel.TS != "1700000050.000400" {
		t.Fatalf("precondition: selected reply = %+v", sel)
	}
	var gotCh ids.ChannelID
	var gotTS ids.MessageTS
	var gotThread ids.ThreadTS
	a.setPermalinkFetcherForTest(func(_ context.Context, ch ids.ChannelID, ts ids.MessageTS, thread ids.ThreadTS) (string, error) {
		gotCh, gotTS, gotThread = ch, ts, thread
		return "https://example.slack.com/archives/C999/p1700000050000400?thread_ts=1700000000.000100&cid=C999", nil
	})

	pressKey(t, a, keyPress('B'))

	if gotCh != "C999" || gotTS != "1700000050.000400" || gotThread != "1700000000.000100" {
		t.Errorf("permalink asked for (%q, %q, %q), want the reply in its thread", gotCh, gotTS, gotThread)
	}
	if len(*opened) != 1 {
		t.Errorf("opened = %q, want the reply's link", *opened)
	}
}

func TestOpenInBrowser_LookupFailureToasts(t *testing.T) {
	a, opened, _ := browserApp(t, "", errors.New("boom"))
	_, cmd := a.Update(keyPress('B'))
	if cmd == nil {
		t.Fatal("B returned no command")
	}
	a.Update(cmd())

	if len(*opened) != 0 {
		t.Errorf("opened = %q after a failed lookup", *opened)
	}
	if got := statusbarText(a); !strings.Contains(got, "Failed to get message link") {
		t.Errorf("status bar = %q, want the failure toast", got)
	}
}

func TestOpenInBrowser_EmptyLinkOpensNothing(t *testing.T) {
	a, opened, lookups := browserApp(t, "", nil)
	pressKey(t, a, keyPress('B'))
	if *lookups != 1 {
		t.Fatalf("lookups = %d, want 1", *lookups)
	}
	if len(*opened) != 0 {
		t.Errorf("opened = %q, want nothing for an empty permalink", *opened)
	}
}

func TestOpenInBrowser_NeedsASelectedMessage(t *testing.T) {
	a, opened, lookups := browserApp(t, "https://example.slack.com/x", nil)
	a.focusedPanel = PanelSidebar
	pressKey(t, a, keyPress('B'))
	if *lookups != 0 || len(*opened) != 0 {
		t.Errorf("sidebar focused: lookups = %d, opened = %q, want none", *lookups, *opened)
	}
}

// Slack does not know an ephemeral's ts, so it has no permalink to open.
func TestOpenInBrowser_RefusesEphemeral(t *testing.T) {
	eph := messages.MessageItem{TS: "1700000001.000200", UserName: "Slackbot", Text: "only you", Ephemeral: true}
	a, opened, lookups := browserApp(t, "https://example.slack.com/x", nil, eph)
	msgs := pressKey(t, a, keyPress('B'))
	if got := toastText(msgs); got != "Only visible to you" {
		t.Errorf("toast = %q", got)
	}
	if *lookups != 0 || len(*opened) != 0 {
		t.Errorf("lookups = %d, opened = %q, want none", *lookups, *opened)
	}
}

// A Home tab hides the messages pane, so B must not act on its selection.
func TestOpenInBrowser_IgnoredOnAppHome(t *testing.T) {
	a, _, _ := browserApp(t, "", nil)
	if !a.appHomeMessageOp(keyPress('B')) {
		t.Error("B is not listed as a message op on an app's Home tab")
	}
}

// Activity, Threads and Drafts draw a list over the channel pane, which
// keeps its selection behind it: B must not open that hidden message.
// The thread pane beside such a list is on screen, so B works there.
func TestOpenInBrowser_ListViewsHideTheChannelPane(t *testing.T) {
	for name, view := range map[string]View{
		"activity": ViewActivity,
		"threads":  ViewThreads,
		"drafts":   ViewDrafts,
	} {
		t.Run(name, func(t *testing.T) {
			a, opened, lookups := browserApp(t, "https://example.slack.com/x", nil)
			a.view = view
			pressKey(t, a, keyPress('B'))
			if *lookups != 0 || len(*opened) != 0 {
				t.Errorf("lookups = %d, opened = %q, want none", *lookups, *opened)
			}

			a.threadPanel.SetThread(messages.MessageItem{TS: "1700000000.000100"},
				[]messages.MessageItem{{TS: "1700000050.000400", UserName: "bob", Text: "reply"}},
				"C999", "1700000000.000100")
			a.threadVisible = true
			a.focusedPanel = PanelThread
			pressKey(t, a, keyPress('B'))
			if len(*opened) != 1 {
				t.Errorf("thread focused: opened = %q, want the reply's link", *opened)
			}
		})
	}
}
