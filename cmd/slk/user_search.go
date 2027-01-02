package main

import (
	"context"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/debuglog"
	"github.com/gammons/slk/internal/slack/edge"
	"github.com/gammons/slk/internal/username"
)

// userSearcher is edgeapi's users/search, the endpoint the official
// client's people search uses. An interface so the mapping below is
// testable without a server.
type userSearcher interface {
	UsersSearch(ctx context.Context, query, currentChannel string, topUsers []string) ([]edge.User, error)
}

// searchUsers runs the new-message picker's people search and records
// every user it returns, so a name found here is known to the rest of
// slk (panes, the @ picker, the cache). e is the edgeapi client to run
// on — a Grid member workspace's search runs through the same user's
// org session, whose token edgeapi accepts — and isInternalTeam is the
// external-flag test for the rows (see searchUsersRemote).
func (wctx *WorkspaceContext) searchUsers(ctx context.Context, e *edge.Client, isInternalTeam func(string) bool, query, currentChannel string, topUsers []string) []core.UserMatch {
	if e == nil {
		return nil
	}
	var record func(edge.User)
	if r := wctx.UserResolver; r != nil {
		// No avatar preload: the picker draws none, and up to 30
		// image fetches per search is traffic nobody asked for. A
		// found user's avatar loads when a pane first draws them.
		// The recorded external flag matches the rows below, so the
		// cache and the picker's next seed agree with what the
		// search just showed.
		record = func(u edge.User) {
			r.recordEdgeUserAs(u, false, u.TeamID != "" && !isInternalTeam(u.TeamID))
		}
	}
	return searchUsersRemote(ctx, e, isInternalTeam, query, currentChannel, topUsers, record)
}

// searchUsersRemote asks the server which people match query and
// converts the answer into picker rows, in the server's order.
//
// slk never enumerates the directory (see connectWorkspace), so this
// is the only way to reach a person whose messages it has not loaded.
// record, when not nil, gets every result, deactivated ones included
// (that is how the flag gets recorded); the rows leave them out,
// because a deactivated account takes no messages.
//
// topUsers is the frecency hint the official client always sends,
// passed on whole and in the caller's order (see edge.UsersSearch).
//
// Returns nil on any failure, which leaves the picker on its local
// matches.
func searchUsersRemote(ctx context.Context, s userSearcher, isInternalTeam func(string) bool, query, currentChannel string, topUsers []string, record func(edge.User)) []core.UserMatch {
	if s == nil || query == "" {
		return nil
	}
	users, err := s.UsersSearch(ctx, query, currentChannel, topUsers)
	if err != nil {
		debuglog.General("new-message picker: users/search for %q: %v (showing local matches only)", query, err)
		return nil
	}
	matches := make([]core.UserMatch, 0, len(users))
	for _, u := range users {
		if record != nil {
			record(u)
		}
		if u.Deleted {
			continue
		}
		matches = append(matches, core.UserMatch{
			ID:          u.ID,
			DisplayName: username.FromProfile(u.Profile.DisplayName, u.Profile.RealName, u.Name),
			Username:    u.Name,
			IsExternal:  u.TeamID != "" && !isInternalTeam(u.TeamID),
		})
	}
	return matches
}
