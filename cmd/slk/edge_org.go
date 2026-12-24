package main

import (
	"github.com/gammons/slk/internal/cache"
	"github.com/gammons/slk/internal/slack/edge"
)

// sameUserOrgEdge is sameUserOrgClient for the edgeapi client: on a
// Grid member workspace, edgeapi answers the member token with
// invalid_auth for search (channels/search, users/search — measured
// 2026-12-24 on a live grid), while the same user's org-level session
// is accepted and returns results ranked across the grid. Nil off a
// grid or without a matching session.
func sameUserOrgEdge(router *workspaceRouter, wctx *WorkspaceContext) *edge.Client {
	if wctx.Client == nil || !wctx.Client.IsGridMember() {
		return nil
	}
	ent, user := wctx.Client.EnterpriseID(), wctx.Client.UserID()
	for _, sibling := range router.All() {
		if sibling.Client == nil || sibling.Client.IsGridMember() {
			continue
		}
		if sibling.Client.EnterpriseID() == ent && sibling.Client.UserID() == user {
			return sibling.Edge
		}
	}
	return nil
}

// orgOrOwnEdge returns the edgeapi client an org-served search should
// run on for wctx's workspace: the same-user org session's client when
// one is connected, else the workspace's own — the same fall-back-to-
// visible-failure rule as orgOrOwnClient.
func orgOrOwnEdge(router *workspaceRouter, wctx *WorkspaceContext) *edge.Client {
	if org := sameUserOrgEdge(router, wctx); org != nil {
		return org
	}
	return wctx.Edge
}

// gridTeamIDs is the set of connected workspaces sharing wctx's grid,
// wctx's own team included: on a grid, a person whose home team is any
// of them is a colleague, not a Slack Connect guest.
func gridTeamIDs(router *workspaceRouter, wctx *WorkspaceContext) map[string]bool {
	internal := map[string]bool{wctx.TeamID: true}
	if wctx.Client == nil {
		return internal
	}
	ent := wctx.Client.EnterpriseID()
	if ent == "" {
		return internal
	}
	for _, sibling := range router.All() {
		if sibling.Client != nil && sibling.Client.EnterpriseID() == ent {
			internal[sibling.TeamID] = true
		}
	}
	return internal
}

// isInternalTeamForSearch is searchUsersRemote's internal-team test for
// a search run on e: the workspace's own team, or — when a Grid member
// workspace's search is routed through the org session — any connected
// team of the same grid.
func isInternalTeamForSearch(router *workspaceRouter, wctx *WorkspaceContext, e *edge.Client) func(string) bool {
	if e == wctx.Edge {
		return func(teamID string) bool { return teamID == wctx.TeamID }
	}
	internal := gridTeamIDs(router, wctx)
	return func(teamID string) bool { return internal[teamID] }
}

// gridExternalUsers subtracts the grid's own people from a workspace's
// external set. ExternalUsers marks anyone whose home team differs
// from the workspace; on a grid that includes colleagues in every
// other member workspace, and the picker would show them as guests.
func gridExternalUsers(db *cache.DB, router *workspaceRouter, wctx *WorkspaceContext, external map[string]bool) map[string]bool {
	if wctx.Client == nil || wctx.Client.EnterpriseID() == "" {
		return external
	}
	internal := gridTeamIDs(router, wctx)
	if len(internal) <= 1 {
		return external
	}
	homes := db.UsersHomeTeams()
	for id := range external {
		if internal[homes[id]] {
			delete(external, id)
		}
	}
	return external
}
