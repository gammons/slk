package main

import (
	"context"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/ui"
)

// joinChannelFor is the ChannelService Join closure. It joins in the
// workspace the request came from (teamID), not whichever workspace is
// active when the command runs: a switch can land while the join is
// still in flight, and joining through the newcomer would either fail
// or fold the wrong workspace's channel into the result.
func joinChannelFor(router *workspaceRouter) core.JoinChannelFunc {
	return func(teamID ids.TeamID, channelID ids.ChannelID, channelName string) core.Msg {
		chIDStr := string(channelID)
		wctx := router.ByID(string(teamID))
		if wctx == nil {
			return nil
		}
		ctx := context.Background()
		joined, err := wctx.Client.JoinChannel(ctx, chIDStr)
		if err != nil {
			return ui.ChannelJoinFailedMsg{ID: chIDStr, Name: channelName, TeamID: wctx.TeamID, Err: err}
		}
		// A permalink join has no name to start with; Slack's response
		// carries the real one.
		if joined == "" {
			joined = channelName
		}
		return ui.ChannelJoinedMsg{ID: chIDStr, Name: joined, TeamID: wctx.TeamID}
	}
}
