package sidebar

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/gammons/slk/internal/core"
)

// catchUpModel is a sidebar with the Catch up row on, reading its unread
// channels from the returned state. C3 is muted.
func catchUpModel() (*Model, map[string]core.ReadState) {
	m := New([]ChannelItem{
		{ID: "C1", Name: "one", Type: "channel"},
		{ID: "C2", Name: "two", Type: "channel"},
		{ID: "C3", Name: "muted", Type: "channel", IsMuted: true},
	})
	state := map[string]core.ReadState{}
	m.SetReadStateReader(func() map[string]core.ReadState { return state })
	m.SetCatchUp(true)
	return &m, state
}

func TestCatchUpRow_ShowsOnlyWhileAnotherConversationIsUnread(t *testing.T) {
	unread := core.ReadState{HasUnread: true}
	for _, tc := range []struct {
		name   string
		unread []string
		active string
		want   string // "" when the row should not be drawn
	}{
		{"nothing unread", nil, "", ""},
		{"two unread, one in a collapsed section", []string{"C1", "C2"}, "", "Catch up •2"},
		{"only a muted channel", []string{"C3"}, "", ""},
		{"only the open channel", []string{"C1"}, "C1", ""},
		{"the open channel and another", []string{"C1", "C2"}, "C1", "Catch up •1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, state := catchUpModel()
			m.SetActiveChannelID(tc.active)
			for _, id := range tc.unread {
				state[id] = unread
			}
			m.Invalidate()

			view := ansi.Strip(m.View(20, 30))
			if tc.want == "" {
				if strings.Contains(view, "Catch up") {
					t.Errorf("Catch up is drawn, want no row:\n%s", view)
				}
				return
			}
			if !strings.Contains(view, tc.want) {
				t.Errorf("view lacks %q:\n%s", tc.want, view)
			}
		})
	}
}

func TestCatchUpRow_GoesWhenEverythingIsRead(t *testing.T) {
	m, state := catchUpModel()
	state["C2"] = core.ReadState{HasUnread: true}
	m.Invalidate()
	for range 3 {
		m.MoveDown()
	}
	if !m.IsCatchUpSelected() {
		t.Fatal("precondition: the row below Activity is not Catch up")
	}

	delete(state, "C2")
	m.Invalidate()

	if view := ansi.Strip(m.View(20, 30)); strings.Contains(view, "Catch up") {
		t.Errorf("Catch up is still drawn with nothing unread:\n%s", view)
	}
	if m.IsCatchUpSelected() {
		t.Error("the cursor is on a row that is gone")
	}
}

func TestCatchUpRow_OffByDefault(t *testing.T) {
	m, state := catchUpModel()
	m.SetCatchUp(false)
	state["C1"] = core.ReadState{HasUnread: true}
	m.Invalidate()

	if view := ansi.Strip(m.View(20, 30)); strings.Contains(view, "Catch up") {
		t.Errorf("Catch up is drawn while the option is off:\n%s", view)
	}
}
