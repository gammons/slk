package ui

import (
	"errors"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/ids"
)

// leaveDoneMsg is the answer to /leave: the conversation it left (empty:
// the workspace itself) and the engine's error, if any.
type leaveDoneMsg struct {
	command   string // as typed: /leave, /close or /part
	origin    commandOrigin
	teamID    string
	channelID string
	name      string
	err       error
}

// slashLeave leaves the conversation the composer belongs to (a thread
// composer's parent channel), or with "space" (or "workspace") the
// workspace on screen, where the engine has one to leave: a Matrix
// space. /close and /part are its aliases. The engine leaves through
// ChannelService.Leave; one that cannot (Slack, for now) reports
// errors.ErrUnsupported, and the command is refused as before.
func slashLeave(name string) commandFunc {
	return func(a *App, args commandArgs) tea.Cmd {
		var channelID, label string
		switch strings.ToLower(strings.TrimSpace(args.Rest)) {
		case "":
			channelID = args.Origin.channelID
			if channelID == "" {
				channelID = a.activeChannelID
			}
			if channelID == "" {
				return a.refuseCommand(args.Origin, "No conversation to leave")
			}
			label = "#" + channelID
			if n, _, ok := a.channels.Lookup(ids.ChannelID(channelID)); ok && n != "" {
				label = "#" + n
			}
		case "space", "workspace":
			label = "this space"
		default:
			return a.refuseCommand(args.Origin, "Usage: "+name+" [space]")
		}
		svc, teamID, origin := a.channels, a.activeTeamID, args.Origin
		return func() tea.Msg {
			err := svc.Leave(ids.TeamID(teamID), ids.ChannelID(channelID))
			return leaveDoneMsg{command: name, origin: origin, teamID: teamID, channelID: channelID, name: label, err: err}
		}
	}
}

// reduceLeaveDone toasts the result. Leaving the conversation on screen
// opens another from the sidebar; leaving a space's workspace is
// followed by the engine switching away from it.
func (a *App) reduceLeaveDone(m leaveDoneMsg) tea.Cmd {
	switch {
	case errors.Is(m.err, errors.ErrUnsupported):
		return a.refuseCommand(m.origin, m.command+" isn't supported in slk yet")
	case m.err != nil:
		return a.refuseCommand(m.origin, "Could not leave "+m.name+": "+m.err.Error())
	}
	toast := toastWithClear(a, "Left "+m.name, 3*time.Second)
	if m.channelID == "" || m.channelID != a.activeChannelID || m.teamID != a.activeTeamID {
		return toast
	}
	for _, item := range a.sidebar.Items() {
		if item.ID != m.channelID {
			return tea.Batch(toast, a.openSidebarChannel(item.ID, item.Name, item.Type, false))
		}
	}
	return toast
}
