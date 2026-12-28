package ui

import (
	"testing"
	"time"
)

func requireChatActivity(t *testing.T, a *App, channel, thread string, typing, working bool) {
	t.Helper()
	gotTyping, gotWorking := a.typing.chatActivity(channel, thread, a.currentUserID)
	if gotTyping != typing || gotWorking != working {
		t.Errorf("chat activity for %s/%s = (%t, %t), want (%t, %t)", channel, thread, gotTyping, gotWorking, typing, working)
	}
}

func TestTypingScopeMatchesExactThreadAndExcludesSelf(t *testing.T) {
	a := botStatusApp(t)
	a.SetCurrentUserID("USELF")
	a.Update(UserTypingMsg{ChannelID: "C1", ThreadTS: "100.1", UserID: "USELF"})
	a.Update(BotStatusMsg{ChannelID: "C1", ThreadTS: "100.1", BotUserID: "USELF", Status: "Thinking"})
	requireChatActivity(t, a, "C1", "100.1", false, false)
	a.Update(BotStatusMsg{ChannelID: "C1", ThreadTS: "100.1", BotUserID: "USELF"})

	a.Update(UserTypingMsg{ChannelID: "C1", ThreadTS: "100.1", UserID: "U1"})
	a.Update(atlasStatus("C1", "100.2", "Thinking"))
	requireChatActivity(t, a, "C1", "100.1", true, false)
	requireChatActivity(t, a, "C1", "100.2", false, true)
	requireChatActivity(t, a, "C1", "", false, true)
	requireChatActivity(t, a, "C2", "100.1", false, false)

	a.Update(UserTypingMsg{ChannelID: "C1", UserID: "U1"})
	requireChatActivity(t, a, "C1", "", true, true)
	requireChatActivity(t, a, "C1", "100.2", false, true)
	if got, want := channelIndicator(a), "alice is typing... · Atlas is working..."; got != want {
		t.Errorf("channel indicator = %q, want %q", got, want)
	}
}

func TestTypingScopeHidesActivityWhenDisabledOrExpired(t *testing.T) {
	a := botStatusApp(t)
	start := time.Unix(200, 0)
	now := start
	a.typing.now = func() time.Time { return now }
	a.Update(UserTypingMsg{ChannelID: "C1", ThreadTS: "100.1", UserID: "U1"})
	a.Update(atlasStatus("C1", "100.1", "Thinking"))
	requireChatActivity(t, a, "C1", "100.1", true, true)

	a.SetTypingEnabled(false)
	requireChatActivity(t, a, "C1", "100.1", false, false)
	a.Update(UserTypingMsg{ChannelID: "C1", ThreadTS: "100.2", UserID: "U1"})
	a.Update(atlasStatus("C1", "100.2", "Thinking"))
	a.SetTypingEnabled(true)
	requireChatActivity(t, a, "C1", "100.2", false, false)

	// The renderer must hide activity even before the expiry tick runs.
	now = start.Add(typingExpiry)
	requireChatActivity(t, a, "C1", "100.1", false, true)
	now = start.Add(botStatusExpiry)
	requireChatActivity(t, a, "C1", "100.1", false, false)
}

func TestTypingScopeWorkspaceSwitchDropsOldActivityWithoutAnotherTicker(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"))
	a.SetTypingEnabled(true)
	a.Update(UserTypingMsg{ChannelID: "C1", ThreadTS: "100.1", UserID: "U1", WorkspaceID: "T2"})
	a.Update(BotStatusMsg{ChannelID: "C1", ThreadTS: "100.1", BotUserID: "UBOT", WorkspaceID: "T2", Status: "Thinking"})
	requireChatActivity(t, a, "C1", "100.1", false, false)

	_, tick := a.Update(UserTypingMsg{ChannelID: "C1", ThreadTS: "100.1", UserID: "U1", WorkspaceID: "T1"})
	if tick == nil {
		t.Fatal("first active-workspace typing event did not start expiry ticker")
	}
	a.Update(BotStatusMsg{ChannelID: "C1", ThreadTS: "100.1", BotUserID: "UBOT", Status: "Thinking"})
	a.Update(BotStatusMsg{ChannelID: "C1", ThreadTS: "100.1", BotUserID: "UBOT", WorkspaceID: "T2"})
	requireChatActivity(t, a, "C1", "100.1", true, true)

	a.Update(WorkspaceSwitchedMsg{TeamID: "T2"})
	requireChatActivity(t, a, "C1", "100.1", false, false)
	a.Update(UserTypingMsg{ChannelID: "C1", ThreadTS: "100.1", UserID: "U1", WorkspaceID: "T1"})
	requireChatActivity(t, a, "C1", "100.1", false, false)
	if _, tick := a.Update(UserTypingMsg{ChannelID: "C1", ThreadTS: "100.1", UserID: "U2"}); tick != nil {
		t.Error("new workspace typing started a second expiry ticker")
	}
	requireChatActivity(t, a, "C1", "100.1", true, false)
}

func TestTypingScopeAcceptsMatrixAccountTypingInSpace(t *testing.T) {
	a := newTestApp(t, withActiveTeam("!space:example.org"))
	a.SetCurrentUserID("@me:example.org")
	a.SetTypingEnabled(true)
	a.Update(UserTypingMsg{ChannelID: "!room:example.org", UserID: "@other:example.org", WorkspaceID: "@foreign:example.org"})
	requireChatActivity(t, a, "!room:example.org", "", false, false)
	a.Update(UserTypingMsg{ChannelID: "!room:example.org", UserID: "@other:example.org", WorkspaceID: "@me:example.org"})
	requireChatActivity(t, a, "!room:example.org", "", true, false)
}

func TestTypingScopePostedMessageClearsOnlyItsAuthorsMatchingTyping(t *testing.T) {
	a := botStatusApp(t)
	a.Update(UserTypingMsg{ChannelID: "C1", UserID: "U1"})
	a.Update(UserTypingMsg{ChannelID: "C1", ThreadTS: "100.1", UserID: "U1"})
	a.Update(UserTypingMsg{ChannelID: "C1", ThreadTS: "100.2", UserID: "U1"})
	a.Update(UserTypingMsg{ChannelID: "C2", ThreadTS: "100.1", UserID: "U1"})
	a.Update(atlasStatus("C1", "100.1", "Thinking"))

	a.Update(botReply("U2"))
	requireChatActivity(t, a, "C1", "100.1", true, true)

	post := botReply("U1")
	post.Message.TS = "200.2"
	post.Message.Ephemeral = true
	a.Update(post)
	requireChatActivity(t, a, "C1", "100.1", true, true)

	post.Message.TS = "200.3"
	post.Message.Ephemeral = false
	a.Update(post)
	requireChatActivity(t, a, "C1", "100.1", false, true)
	requireChatActivity(t, a, "C1", "100.2", true, false)
	requireChatActivity(t, a, "C2", "100.1", true, false)
	requireChatActivity(t, a, "C1", "", true, true)

	post.Message.TS = "200.4"
	post.Message.ThreadTS = "200.4" // A thread parent is posted at the conversation root.
	a.Update(post)
	requireChatActivity(t, a, "C1", "", false, true)

	post = botReply("UBOT")
	post.Message.TS = "200.5"
	post.Message.ThreadTS = "100.2"
	a.Update(post)
	requireChatActivity(t, a, "C1", "100.1", false, false)
	requireChatActivity(t, a, "C1", "100.2", true, false)
}
