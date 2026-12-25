package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/sidebar"
	"github.com/gammons/slk/internal/ui/wintree"
)

func TestSetChannelHeaderShowsChannelTopic(t *testing.T) {
	a := newPeerStatusTestApp(t)
	a.SetChannels([]sidebar.ChannelItem{
		{ID: "D1", Name: "alice", Type: "dm", DMUserID: "U1", Topic: "ignored DM topic"},
		{ID: "C1", Name: "general", Type: "channel", Topic: "Ship the release"},
	})
	mp := messages.New(nil, "")
	a.presence.setChannelHeader(a, mp, "general", "C1")
	if got := mp.View(10, 80); !strings.Contains(got, "Ship the release") {
		t.Errorf("channel header lacks room topic:\n%s", got)
	}
	a.presence.setChannelHeader(a, mp, "alice", "D1")
	if got := mp.View(10, 80); strings.Contains(got, "ignored DM topic") {
		t.Errorf("DM header drew room topic instead of peer status:\n%s", got)
	}
}

func TestRoomTopicChangesUpdateOpenHeaders(t *testing.T) {
	a := newPeerStatusTestApp(t)
	a.activeTeamID = "T1"
	_, _ = a.Update(tea.WindowSizeMsg{Width: 200, Height: 60})
	a.SetChannels([]sidebar.ChannelItem{
		{ID: "D1", Name: "alice", Type: "dm", DMUserID: "U1"},
		{ID: "C1", Name: "general", Type: "channel", Topic: "Old topic"},
	})
	_, _ = a.Update(ChannelSelectedMsg{ID: "C1", Name: "general", Type: "channel"})
	if got := a.messagepane.View(10, 80); !strings.Contains(got, "Old topic") {
		t.Fatalf("opening channel header lacks initial topic:\n%s", got)
	}

	_, _ = a.Update(ConversationOpenedMsg{
		TeamID: "T1",
		Item:   sidebar.ChannelItem{ID: "C1", Name: "general", Type: "channel", Topic: "New topic"},
	})
	got := a.messagepane.View(10, 80)
	if !strings.Contains(got, "New topic") || strings.Contains(got, "Old topic") {
		t.Fatalf("live topic change did not refresh the open header:\n%s", got)
	}

	// A split window showing the channel is refreshed too.
	oldWin := a.focusedWin
	oldModel := a.winModels[oldWin]
	if a.splitWindow(wintree.SplitSideBySide) != nil {
		t.Fatal("split refused; want room at 200x60")
	}
	_, _ = a.Update(SectionsRefreshedMsg{
		TeamID: "T1",
		Channels: []sidebar.ChannelItem{
			{ID: "C1", Name: "general", Type: "channel", Topic: "Split topic"},
		},
	})
	if oldModel == a.messagepane {
		t.Fatal("split did not create a separate window model")
	}
	if got := oldModel.View(10, 80); !strings.Contains(got, "Split topic") || strings.Contains(got, "New topic") {
		t.Fatalf("unfocused split window kept the old topic:\n%s", got)
	}

	// Clearing the topic removes the header's second line.
	_, _ = a.Update(ConversationOpenedMsg{
		TeamID: "T1",
		Item:   sidebar.ChannelItem{ID: "C1", Name: "general", Type: "channel"},
	})
	if got := a.messagepane.View(10, 80); strings.Contains(got, "Split topic") {
		t.Fatalf("cleared topic still shown:\n%s", got)
	}
}

// A room opened from the finder that lives in another space has no
// sidebar row in the active workspace; its finder row still carries the
// topic, and a live finder update refreshes an open header.
func TestFinderRoomTopicShownAndUpdated(t *testing.T) {
	a := newPeerStatusTestApp(t)
	a.activeTeamID = "T1"
	_, _ = a.Update(tea.WindowSizeMsg{Width: 200, Height: 60})
	a.channelFinder.Upsert(core.ChannelFinderItem{
		ID: "!other:example.com", Name: "other-space", Type: "channel", Topic: "Finder topic",
	})
	_, _ = a.Update(ChannelSelectedMsg{
		ID: "!other:example.com", Name: "other-space", Type: "channel",
	})
	if got := a.messagepane.View(10, 80); !strings.Contains(got, "Finder topic") {
		t.Fatalf("finder room header lacks topic:\n%s", got)
	}

	_, _ = a.Update(ChannelFinderItemUpdatedMsg{Item: core.ChannelFinderItem{
		ID: "!other:example.com", Name: "other-space", Type: "channel", Topic: "Live finder topic",
	}})
	got := a.messagepane.View(10, 80)
	if !strings.Contains(got, "Live finder topic") || strings.Contains(got, "Finder topic") {
		t.Fatalf("finder topic update did not refresh open header:\n%s", got)
	}
}
