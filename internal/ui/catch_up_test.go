package ui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ui/sidebar"
)

// Clicking the row is covered by TestSidebarClickAgreesWithEnter.
func TestCatchUpRow_EnterOpensTheNextUnreadConversation(t *testing.T) {
	a := newTestApp(t, withActiveChannel("D1"), withChannels(
		sidebar.ChannelItem{ID: "D1", Name: "alice", Type: "dm"},
		sidebar.ChannelItem{ID: "D2", Name: "bob", Type: "dm"},
	))
	a.sidebar.SetReadStateReader(func() map[string]core.ReadState {
		return map[string]core.ReadState{"D2": {HasUnread: true}}
	})
	a.SetSidebarCatchUp(true)
	a.focusedPanel = PanelSidebar
	for range 3 {
		a.sidebar.MoveDown()
	}
	if !a.sidebar.IsCatchUpSelected() {
		t.Fatal("precondition: Catch up is not the row below Activity")
	}

	_, cmd := a.Update(keyCode(tea.KeyEnter))

	if opened := deliveredMsgs[ChannelSelectedMsg](t, cmd); len(opened) != 1 || opened[0].ID != "D2" {
		t.Errorf("opened = %+v, want D2", opened)
	}
}
