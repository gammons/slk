// internal/ui/open_channel.go
//
// Switching to a channel the user picked, shared by the channel finder
// and /open.
package ui

import (
	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/ui/channelfinder"
)

// openChannel switches to a channel the user picked. One they are in is
// selected at once; one they are not is joined first, and
// ChannelJoinedMsg (reducer_channels) folds it into the sidebar and
// selects it.
func (a *App) openChannel(r channelfinder.ChannelResult) tea.Cmd {
	if r.Joined {
		// Active first: a row the sidebar hides (a deactivated peer's
		// DM, a stale one) is only shown, and so selectable, while it
		// is the active conversation. Not during an upload:
		// reduceChannelSelected refuses the switch then (and says so),
		// and the conversation on screen must stay the active row.
		if !a.compose.Uploading() && !a.threadCompose.Uploading() {
			a.sidebar.SetActiveChannelID(r.ID)
			a.sidebar.SelectByID(r.ID)
		}
		return func() tea.Msg {
			return ChannelSelectedMsg{ID: r.ID, Name: r.Name, Type: r.Type}
		}
	}
	channels := a.channels
	id, name := ids.ChannelID(r.ID), r.Name
	team := a.activeTeamID
	return func() tea.Msg {
		msg := channels.Join(ids.TeamID(team), id, name)
		// Stamp the workspace the join was started in, so a result
		// arriving after a switch is dropped instead of folded into
		// the workspace now on screen.
		switch m := msg.(type) {
		case ChannelJoinedMsg:
			m.TeamID = team
			return m
		case ChannelJoinFailedMsg:
			m.TeamID = team
			return m
		}
		return msg
	}
}
