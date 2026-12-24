package main

import (
	"testing"

	"github.com/gammons/slk/internal/ui"
)

// A join must run in the workspace the user asked from, not whichever
// workspace is active when the queued command finally executes: a
// switch can land while the join is in flight.
func TestJoinChannelFor_UsesOriginatingWorkspace(t *testing.T) {
	bodies := map[string]string{
		"/api/conversations.join": `{"ok":true,"channel":{"id":"C1","name":"general"}}`,
	}
	fromWorkspace := newFakeSlack(t, bodies)
	otherWorkspace := newFakeSlack(t, bodies)

	router := newWorkspaceRouter()
	router.Add(&WorkspaceContext{TeamID: "T1", Client: newTestClient(t, fromWorkspace.Server)})
	router.Add(&WorkspaceContext{TeamID: "T2", Client: newTestClient(t, otherWorkspace.Server)})
	// The switch landed while the join command was queued.
	router.Set(router.ByID("T2"))

	msg := joinChannelFor(router)("T1", "C1", "general")
	joined, ok := msg.(ui.ChannelJoinedMsg)
	if !ok {
		t.Fatalf("join = %#v, want ChannelJoinedMsg", msg)
	}
	if joined.ID != "C1" || joined.Name != "general" || joined.TeamID != "T1" {
		t.Errorf("joined = %+v, want C1/general in T1", joined)
	}

	otherWorkspace.mu.Lock()
	otherCalls := len(otherWorkspace.reqs)
	otherWorkspace.mu.Unlock()
	if otherCalls != 0 {
		t.Errorf("the active workspace T2 received %d join requests, want none", otherCalls)
	}
	fromWorkspace.mu.Lock()
	fromCalls := len(fromWorkspace.reqs)
	fromWorkspace.mu.Unlock()
	if fromCalls != 1 {
		t.Errorf("the originating workspace T1 received %d join requests, want one", fromCalls)
	}
}
