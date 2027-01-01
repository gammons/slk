//go:build goolm && sqlite_fts5

package matrix

import (
	"reflect"
	"testing"

	tea "charm.land/bubbletea/v2"
	"go.mau.fi/gomuks/pkg/hicli/database"
	"go.mau.fi/gomuks/pkg/hicli/jsoncmd"
	"maunium.net/go/mautrix/id"

	"github.com/gammons/slk/internal/ui"
)

// A backgrounded account sends the TUI only its rail, read-state changes
// and toasts; brought back, it sends everything again.
func TestBackgroundEmit(t *testing.T) {
	var got []tea.Msg
	b := &Backend{}
	b.SetSender(func(msg tea.Msg) { got = append(got, msg) })
	all := []tea.Msg{
		ui.WorkspacesChangedMsg{},
		ui.ReadStateChangedMsg{},
		ui.ToastMsg{Text: "invited"},
		ui.NewMessageMsg{},
		ui.UserTypingMsg{},
		ui.ConnectionStateMsg{},
		ui.SectionsRefreshedMsg{},
	}

	b.SetBackground(true)
	for _, msg := range all {
		b.emit(msg)
	}
	if len(got) != 3 {
		t.Fatalf("background: sent %d messages %v, want the rail, read state and toast", len(got), got)
	}
	for i, want := range all[:3] {
		if reflect.TypeOf(got[i]) != reflect.TypeOf(want) {
			t.Errorf("background message %d: got %T, want %T", i, got[i], want)
		}
	}

	got = nil
	b.SetBackground(false)
	for _, msg := range all {
		b.emit(msg)
	}
	if len(got) != len(all) {
		t.Errorf("foreground: sent %d messages, want %d", len(got), len(all))
	}
}

// The room last opened does not notify while it is on screen, and does
// once another account's workspace is.
func TestBackgroundNotifiesOpenRoom(t *testing.T) {
	n := &fakeNotifier{}
	b := &Backend{
		Notifier:   n,
		names:      map[id.UserID]string{"@beth:example.com": "beth"},
		activeRoom: "!open",
	}
	note := jsoncmd.SyncNotification{Event: &database.Event{RoomID: "!open", Sender: "@beth:example.com"}}
	b.notify(note)
	if len(n.titles) != 0 {
		t.Fatalf("on screen: got %d notifications, want 0", len(n.titles))
	}
	b.SetBackground(true)
	b.notify(note)
	if len(n.titles) != 1 {
		t.Errorf("background: got %d notifications, want 1", len(n.titles))
	}
}
