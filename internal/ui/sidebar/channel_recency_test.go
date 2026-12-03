package sidebar

import (
	"strings"
	"testing"

	"github.com/gammons/slk/internal/core"
)

func channelRecencyModel() Model {
	m := New([]ChannelItem{
		{ID: "C-alpha", Name: "alpha", Type: "channel"},
		{ID: "C-bravo", Name: "bravo", Type: "private"},
		{ID: "C-charlie", Name: "charlie", Type: "channel"},
		{ID: "C-delta", Name: "delta", Type: "channel"},
		{ID: "D-zulu", Name: "Zulu", Type: "dm"},
		{ID: "D-yankee", Name: "Yankee", Type: "dm"},
	})
	m.SetReadStateReader(func() map[string]core.ReadState {
		return map[string]core.ReadState{
			"C-alpha":   {LastReadTS: "100.000000"},
			"C-bravo":   {LastReadTS: "200.000000", LatestTS: "300.000000"},
			"C-charlie": {LastReadTS: "250.000000", HasUnread: true},
			"D-zulu":    {LastReadTS: "900.000000"},
		}
	})
	return m
}

func channelNames(m Model) []string {
	var out []string
	for _, item := range m.VisibleItems() {
		if isChannelRow(item) {
			out = append(out, item.Name)
		}
	}
	return out
}

func TestSortChannelsByRecency(t *testing.T) {
	m := channelRecencyModel()
	m.SetChannelSort(true, false)
	// bravo's newest message beats charlie's read mark, then alpha;
	// delta has no read state, so it goes last. charlie's unread does
	// not count without boostUnreads.
	if got := strings.Join(channelNames(m), ","); got != "bravo,charlie,alpha,delta" {
		t.Errorf("channel order = %q, want recent then unreadable", got)
	}
	// DMs keep their own setting, alphabetical here.
	if got := strings.Join(dmNames(m), ","); got != "Yankee,Zulu" {
		t.Errorf("DM order = %q, want alphabetical", got)
	}
}

func TestSortChannelsBoostUnreads(t *testing.T) {
	m := channelRecencyModel()
	m.SetChannelSort(true, true)
	if got := strings.Join(channelNames(m), ","); got != "charlie,bravo,alpha,delta" {
		t.Errorf("channel order = %q, want unread first then recent", got)
	}
}

func TestSortChannelsOffIsAlphabetical(t *testing.T) {
	m := channelRecencyModel()
	m.SetChannelSort(true, true)
	m.SetChannelSort(false, true)
	if got := strings.Join(channelNames(m), ","); got != "alpha,bravo,charlie,delta" {
		t.Errorf("channel order = %q, want alphabetical", got)
	}
}

// A read mark reorders channels on Invalidate, as it does DMs.
func TestSortChannelsFollowsReadState(t *testing.T) {
	m := channelRecencyModel()
	m.SetChannelSort(true, false)
	m.SetReadStateReader(func() map[string]core.ReadState {
		return map[string]core.ReadState{
			"C-alpha": {LastReadTS: "999.000000"},
		}
	})
	m.Invalidate()
	if got := channelNames(m)[0]; got != "alpha" {
		t.Errorf("first channel = %q, want alpha after its read mark", got)
	}
}

// Pinned channels (ChannelOrder > 0) keep their configured place.
func TestSortChannelsKeepsPinned(t *testing.T) {
	m := channelRecencyModel()
	items := m.Items()
	for i := range items {
		if items[i].ID == "C-delta" {
			items[i].ChannelOrder = 1
		}
	}
	m.SetItems(items)
	m.SetChannelSort(true, false)
	if got := strings.Join(channelNames(m), ","); got != "delta,bravo,charlie,alpha" {
		t.Errorf("channel order = %q, want pinned delta first", got)
	}
}
