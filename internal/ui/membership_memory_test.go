package ui

import (
	"fmt"
	"maps"
	"reflect"
	"testing"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ui/compose"
	"github.com/gammons/slk/internal/ui/messages"
)

func assertMentionMembership(t *testing.T, model *compose.Model, want map[string]bool) {
	t.Helper()
	got := make(map[string]bool)
	for _, user := range model.MentionUsers() {
		got[user.ID] = user.InChannel
	}
	if !maps.Equal(got, want) {
		t.Errorf("channel %q mentions = %v, want %v", model.ActiveChannel(), got, want)
	}
}

func TestMembershipKeepsActiveSnapshotsAndUnpinsClosedThread(t *testing.T) {
	app := NewApp()
	app.SetInitialChannel("main", "general", nil)
	parent := messages.MessageItem{TS: "100.0"}
	app.openThreadPanel(parent, "main", "100.0")
	people := map[string]string{"U1": "alice", "U2": "bob", "UG": "guest"}
	app.SetExternalUsers(map[string]bool{"UG": true})
	app.SetUserNames(people)
	app.SetChannelMembership("main", []string{"U1"})
	assertMentionMembership(t, &app.compose, map[string]bool{"U1": true, "U2": false})
	assertMentionMembership(t, &app.threadCompose, map[string]bool{"U1": true, "U2": false})

	app.openThreadPanel(parent, "thread", "100.0")
	app.SetChannelMembership("thread", nil)
	for i := range 21 {
		app.SetChannelMembership(fmt.Sprintf("inactive-%d", i), []string{"U2"})
	}
	// Rebuild both pickers so stale derived rows can't hide eviction of a pinned set.
	app.SetUserNames(people)
	assertMentionMembership(t, &app.compose, map[string]bool{"U1": true, "U2": false})
	assertMentionMembership(t, &app.threadCompose, map[string]bool{"U1": false, "U2": false})

	app.CloseThread()
	for i := range 21 {
		app.SetChannelMembership(fmt.Sprintf("later-%d", i), []string{"U2"})
	}
	app.openThreadPanel(parent, "thread", "100.0")
	assertMentionMembership(t, &app.threadCompose, map[string]bool{"U1": true, "U2": true, "UG": true})
}

func TestMembershipPromotesInactiveSnapshotBeforeDemotingOutgoingChannel(t *testing.T) {
	app := NewApp()
	app.SetUserNames(map[string]string{"U1": "alice", "U2": "bob"})
	app.compose.SetActiveChannel("outgoing")
	app.SetChannelMembership("outgoing", []string{"U2"})
	for i := range 20 {
		app.SetChannelMembership(fmt.Sprintf("recent-%d", i), []string{"U1"})
	}

	// The oldest of 20 inactive snapshots must still be there when selected.
	app.compose.SetActiveChannel("recent-0")
	assertMentionMembership(t, &app.compose, map[string]bool{"U1": true, "U2": false})
	app.compose.SetActiveChannel("outgoing")
	assertMentionMembership(t, &app.compose, map[string]bool{"U1": false, "U2": true})
	app.SetChannelMembership("new", []string{"U1"})
	app.compose.SetActiveChannel("recent-1")
	assertMentionMembership(t, &app.compose, map[string]bool{"U1": true, "U2": true})
	app.compose.SetActiveChannel("recent-0")
	assertMentionMembership(t, &app.compose, map[string]bool{"U1": true, "U2": false})
}

func TestWorkspaceSwitchDropsMentionSnapshotsButKeepsDrafts(t *testing.T) {
	app := NewApp()
	app.activeTeamID = "T1"
	app.SetInitialChannel("C1", "general", nil)
	parent := messages.MessageItem{TS: "100.0"}
	app.openThreadPanel(parent, "C2", "100.0")
	app.SetChannelMembership("C1", []string{"U1"})
	app.SetChannelMembership("C2", []string{"U1"})
	app.SetChannelMembership("C3", []string{"U1"})
	app.compose.SetValue("main draft")
	app.threadCompose.SetValue("thread draft")
	attachment := core.PendingAttachment{Filename: "keep.png", Bytes: []byte{1}, Size: 1}
	app.compose.AddAttachment(attachment)
	app.threadCompose.AddAttachment(attachment)

	people := map[string]string{"U1": "alice", "U2": "bob"}
	_, _ = app.Update(WorkspaceSwitchedMsg{TeamID: "T2", UserNames: people})
	app.SetInitialChannel("C1", "general", nil)
	app.openThreadPanel(parent, "C2", "100.0")
	// An outgoing workspace's result can still be queued when the switch lands.
	_, _ = app.Update(ChannelMembershipMsg{TeamID: "T1", ChannelID: "C1", MemberIDs: []string{"U1"}})
	unknown := map[string]bool{"U1": true, "U2": true}
	assertMentionMembership(t, &app.compose, unknown)
	assertMentionMembership(t, &app.threadCompose, unknown)
	app.compose.SetActiveChannel("C3")
	assertMentionMembership(t, &app.compose, unknown)
	if app.compose.Value() != "" || app.threadCompose.Value() != "" || len(app.compose.Attachments()) != 0 || len(app.threadCompose.Attachments()) != 0 {
		t.Error("outgoing drafts appeared in the incoming workspace")
	}

	_, _ = app.Update(WorkspaceSwitchedMsg{TeamID: "T1", UserNames: people})
	app.SetInitialChannel("C1", "general", nil)
	app.openThreadPanel(parent, "C2", "100.0")
	if got := app.compose.Value(); got != "main draft" {
		t.Errorf("restored main text = %q, want main draft", got)
	}
	if got := app.threadCompose.Value(); got != "thread draft" {
		t.Errorf("restored thread text = %q, want thread draft", got)
	}
	for name, model := range map[string]*compose.Model{"main": &app.compose, "thread": &app.threadCompose} {
		if got := model.Attachments(); !reflect.DeepEqual(got, []core.PendingAttachment{attachment}) {
			t.Errorf("restored %s attachments = %+v, want %+v", name, got, attachment)
		}
	}
}
