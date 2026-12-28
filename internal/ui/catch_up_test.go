package ui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ui/sidebar"
)

// Clicking the row is covered by TestSidebarClickAgreesWithEnter.
func TestCatchUpRow_EnterOpensTheNextUnreadConversation(t *testing.T) {
	for _, keepFocus := range []bool{false, true} { // [sidebar] enter_keeps_focus
		a := newTestApp(t, withActiveChannel("D1"), withChannels(
			sidebar.ChannelItem{ID: "D1", Name: "alice", Type: "dm"},
			sidebar.ChannelItem{ID: "D2", Name: "bob", Type: "dm"},
		))
		a.sidebar.SetReadStateReader(func() map[string]core.ReadState {
			return map[string]core.ReadState{"D2": {HasUnread: true}}
		})
		a.SetSidebarCatchUp(true)
		a.enterKeepsFocus = keepFocus
		a.focusedPanel = PanelSidebar
		for range 3 {
			a.sidebar.MoveDown()
		}
		if !a.sidebar.IsCatchUpSelected() {
			t.Fatal("precondition: Catch up is not the row below Activity")
		}

		_, cmd := a.Update(keyCode(tea.KeyEnter))

		opened := deliveredMsgs[ChannelSelectedMsg](t, cmd)
		if len(opened) != 1 || opened[0].ID != "D2" || opened[0].KeepFocus != keepFocus {
			t.Errorf("opened = %+v, want D2 with KeepFocus %v", opened, keepFocus)
		}
	}
}
