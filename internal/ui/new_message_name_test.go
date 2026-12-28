package ui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/gammons/slk/internal/ui/messages"
)

// A name resolution can land before the event that shows the author (the
// resolver and the WebSocket handler run on different goroutines), so the
// item is built with the raw user ID. The reducer must use the name the
// UI already holds instead of rendering the ID.
func TestNewMessageUsesKnownAuthorName(t *testing.T) {
	app := newTestApp(t, withSize(100, 40), withActiveChannel("C1"))
	app.SetUserNames(map[string]string{"U1": "Alice Chen"})

	app.Update(NewMessageMsg{ChannelID: "C1", Message: messages.MessageItem{
		TS: "1.0", UserID: "U1", UserName: "U1", Text: "hello",
	}})

	msgs := app.messagepane.Messages()
	if len(msgs) != 1 {
		t.Fatalf("pane holds %d messages, want 1", len(msgs))
	}
	if msgs[0].UserName != "Alice Chen" {
		t.Fatalf("author = %q, want the resolved name", msgs[0].UserName)
	}
}

// The same race on a load: a fetch asks for the author's name while it
// converts the page, and the answer can be applied before the page is.
// No later resolution repairs the rows, since the UI drops one that
// changes nothing.
func TestLoadedMessagesUseKnownAuthorName(t *testing.T) {
	raw := func(ts, threadTS string) messages.MessageItem {
		return messages.MessageItem{TS: ts, ThreadTS: threadTS, UserID: "U1", UserName: "U1", Text: "hello"}
	}
	channel := func(a *App) []messages.MessageItem { return a.messagepane.Messages() }
	cases := []struct {
		name string
		msg  tea.Msg
		rows func(*App) []messages.MessageItem
	}{
		{"channel", MessagesLoadedMsg{ChannelID: "C1", Messages: []messages.MessageItem{raw("1.0", "")}}, channel},
		{"older", OlderMessagesLoadedMsg{ChannelID: "C1", AnchorTS: "5.0", Messages: []messages.MessageItem{raw("1.0", "")}}, func(a *App) []messages.MessageItem {
			return a.messagepane.Messages()[:1]
		}},
		{"around", MessagesAroundLoadedMsg{ChannelID: "C1", TargetTS: "1.0", Messages: []messages.MessageItem{raw("1.0", "")}}, channel},
		{"thread", ThreadRepliesLoadedMsg{ThreadTS: "5.0", Replies: []messages.MessageItem{raw("6.0", "5.0")}}, func(a *App) []messages.MessageItem {
			return a.threadPanel.Replies()
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			app := newTestApp(t, withSize(100, 40), withActiveChannel("C1"), withMessages(messages.MessageItem{TS: "5.0", UserID: "U2", UserName: "Bob"}))
			openThreadPanel(app, "C1", "5.0")
			app.SetUserNames(map[string]string{"U1": "Alice Chen"})

			app.Update(c.msg)

			rows := c.rows(app)
			var got *messages.MessageItem
			for i := range rows {
				if rows[i].UserID == "U1" {
					got = &rows[i]
					break
				}
			}
			if got == nil {
				t.Fatalf("rows = %+v, want the loaded message", rows)
			}
			if got.UserName != "Alice Chen" {
				t.Fatalf("author = %q, want the resolved name", got.UserName)
			}
		})
	}
}
