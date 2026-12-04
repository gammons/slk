// internal/ui/channel_info.go
//
// K on the sidebar: the selected DM's profile, or a read-only prompt
// with the selected channel's info.
package ui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/bubbles/confirmprompt"
	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/sidebar"
)

// noSidebarInfoToast answers K on a row that is not a conversation
// (Threads, Activity, a section header).
const noSidebarInfoToast = "No info for this row"

func (a *App) openSidebarInfo() tea.Cmd {
	item, ok := a.sidebar.SelectedItem()
	if !ok {
		return toastWithClear(a, noSidebarInfoToast, 2*time.Second)
	}
	if item.DMUserID != "" {
		return a.openUserProfileFor(item.DMUserID, noSidebarInfoToast)
	}
	return a.openChannelInfo(item)
}

// openChannelInfo opens the info prompt for item and returns its fetch.
func (a *App) openChannelInfo(item sidebar.ChannelItem) tea.Cmd {
	a.openConfirmChoice(channelInfoChoice(item, "Loading…"))
	a.channelInfoSeq = a.confirmPromptSeq
	svc, seq, teamID := a.channels, a.confirmPromptSeq, a.activeTeamID
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		info, err := svc.Info(ctx, ids.TeamID(teamID), ids.ChannelID(item.ID))
		return ChannelInfoLoadedMsg{Seq: seq, Item: item, Info: info, Err: err}
	}
}

// closeChannelInfo closes the info prompt if it is showing, and drops
// its fetch: the workspace it belongs to is being left.
func (a *App) closeChannelInfo() {
	if a.confirmPrompt.IsVisible() && a.confirmPromptSeq == a.channelInfoSeq {
		a.confirmPrompt.Close()
	}
	a.confirmPromptSeq++
}

// applyChannelInfo fills the prompt the fetch was made for, if it is
// still the one showing.
func (a *App) applyChannelInfo(m ChannelInfoLoadedMsg) {
	if m.Seq != a.confirmPromptSeq || !a.confirmPrompt.IsVisible() {
		return
	}
	if m.Err != nil {
		a.confirmPrompt.OpenChoice(channelInfoChoice(m.Item, "Couldn't load channel info: "+m.Err.Error()))
		return
	}
	facts := []string{}
	switch m.Info.Members {
	case 0:
	case 1:
		facts = append(facts, "1 member")
	default:
		facts = append(facts, fmt.Sprintf("%d members", m.Info.Members))
	}
	if !m.Info.Created.IsZero() {
		facts = append(facts, "created "+m.Info.Created.Format("Jan 2, 2006"))
	}
	var lines []string
	if len(facts) > 0 {
		lines = append(lines, strings.Join(facts, " · "))
	}
	user := func(id string) (string, bool) {
		n, ok := a.userNames[id]
		return n, ok && n != ""
	}
	channel := func(id string) (string, bool) {
		name, _, ok := a.channels.Lookup(ids.ChannelID(id))
		return name, ok
	}
	purpose := m.Info.Purpose
	if m.Item.Type == "group_dm" {
		// Slack sets it to "Group messaging with: @handle …"; the title already names them.
		purpose = ""
	}
	var fields []string
	for _, f := range []struct{ label, text string }{{"Topic", m.Info.Topic}, {"Purpose", purpose}} {
		if f.text != "" {
			fields = append(fields, f.label+": "+messages.FlattenMrkdwnWithUserGroups(f.text, user, channel, a.userGroups))
		}
	}
	// The prompt caps its body and does not scroll: give each field a
	// share of what the header leaves, so a long topic can't push the
	// purpose out.
	header := channelInfoChoice(m.Item, lines...)
	room, width := a.confirmPrompt.BodyRoom(header.Title)
	room -= len(confirmprompt.WrapLines(header.Body, width, 0))
	for _, f := range fitFields(fields, room, width) {
		lines = append(lines, strings.Join(f, "\n"))
	}
	a.confirmPrompt.OpenChoice(channelInfoChoice(m.Item, lines...))
}

// fitFields wraps each field to width and splits room lines between
// them: a field shorter than its even share gives the rest to the
// others. A field with no line left is dropped; a cut one ends in "…".
func fitFields(fields []string, room, width int) [][]string {
	wrapped := make([][]string, len(fields))
	order := make([]int, len(fields))
	for i, f := range fields {
		wrapped[i], order[i] = confirmprompt.WrapLines(f, width, 0), i
	}
	sort.SliceStable(order, func(x, y int) bool { return len(wrapped[order[x]]) < len(wrapped[order[y]]) })
	room = max(room, 0)
	for n, i := range order {
		share := room / (len(order) - n)
		if len(wrapped[i]) > share {
			wrapped[i] = confirmprompt.WrapLines(fields[i], width, share)
			if share == 0 {
				wrapped[i] = nil
			}
		}
		room -= len(wrapped[i])
	}
	var out [][]string
	for _, w := range wrapped {
		if len(w) > 0 {
			out = append(out, w)
		}
	}
	return out
}

func channelInfoChoice(item sidebar.ChannelItem, lines ...string) confirmprompt.Choice {
	kind := "Channel"
	switch item.Type {
	case "private":
		kind = "Private channel"
	case "group_dm":
		kind = "Group DM"
	case "dm", "app":
		kind = "Direct message"
	}
	return confirmprompt.Choice{
		Title: messages.ChannelGlyph(item.Type) + " " + item.Name,
		Body:  strings.Join(append([]string{kind}, lines...), "\n"),
		Buttons: []confirmprompt.Button{{
			Label: "close",
			Hint:  "K / esc / q",
			Keys:  key.NewBinding(key.WithKeys("K", "esc", "q")),
		}},
	}
}
