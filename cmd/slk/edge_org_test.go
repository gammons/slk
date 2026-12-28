package main

import (
	"testing"

	slackclient "github.com/gammons/slk/internal/slack"
	"github.com/gammons/slk/internal/slack/edge"
)

// edgeapi answers a Grid member token with invalid_auth for search,
// and the same user's org-level session with results. The search
// wiring must pick the org session's edge client, falling back to the
// workspace's own off a grid or without a matching session.
func TestOrgOrOwnEdge(t *testing.T) {
	member := &WorkspaceContext{
		TeamID: "T1",
		Client: slackclient.NewSessionClient("T1", "E1", "U1"),
		Edge:   edge.New("xoxc-member", "T1", nil),
	}
	otherUser := &WorkspaceContext{
		TeamID: "E9",
		Client: slackclient.NewSessionClient("E9", "E1", "U2"),
		Edge:   edge.New("xoxc-other", "E9", nil),
	}
	sameUser := &WorkspaceContext{
		TeamID: "E1",
		Client: slackclient.NewSessionClient("E1", "E1", "U1"),
		Edge:   edge.New("xoxc-org", "E1", nil),
	}

	router := newWorkspaceRouter()
	router.Add(member)
	router.Add(otherUser)

	if got := orgOrOwnEdge(router, member); got != member.Edge {
		t.Fatal("orgOrOwnEdge routed a search through another user's session")
	}

	router.Add(sameUser)
	if got := orgOrOwnEdge(router, member); got != sameUser.Edge {
		t.Fatal("orgOrOwnEdge did not route through the same user's org-level session")
	}
	if got := sameUserOrgEdge(router, otherUser); got != nil {
		t.Fatal("a second account's org session was selected for a member")
	}
}

// On an org-routed search, a person whose home team is any connected
// workspace of the same grid is internal; only a team outside the grid
// is a Slack Connect guest. The workspace's own search keeps the
// single-team rule.
func TestIsInternalTeamForSearch(t *testing.T) {
	member := &WorkspaceContext{
		TeamID: "T1",
		Client: slackclient.NewSessionClient("T1", "E1", "U1"),
		Edge:   edge.New("xoxc-member", "T1", nil),
	}
	member2 := &WorkspaceContext{
		TeamID: "T2",
		Client: slackclient.NewSessionClient("T2", "E1", "U1"),
		Edge:   edge.New("xoxc-member2", "T2", nil),
	}
	org := &WorkspaceContext{
		TeamID: "E1",
		Client: slackclient.NewSessionClient("E1", "E1", "U1"),
		Edge:   edge.New("xoxc-org", "E1", nil),
	}

	router := newWorkspaceRouter()
	router.Add(member)
	router.Add(member2)
	router.Add(org)

	own := isInternalTeamForSearch(router, member, member.Edge)
	if !own("T1") || own("T2") {
		t.Fatal("the workspace's own search must keep the single-team rule")
	}

	grid := isInternalTeamForSearch(router, member, org.Edge)
	for _, team := range []string{"T1", "T2"} {
		if !grid(team) {
			t.Errorf("team %s of the same grid read as external", team)
		}
	}
	if grid("T9") || grid("") {
		t.Error("a team outside the grid, or none, read as internal")
	}
}
