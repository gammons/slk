package ui

import (
	"testing"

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
