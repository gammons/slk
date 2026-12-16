package ui

import (
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/core"
	imgpkg "github.com/gammons/slk/internal/image"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/sidebar"
)

func chatStatusApp(t *testing.T, item sidebar.ChannelItem) *App {
	t.Helper()
	a := NewApp()
	a.SetTypingEnabled(true)
	a.typing.now = func() time.Time { return time.Unix(1, 0) }
	a.Update(tea.WindowSizeMsg{Width: 200, Height: 30})
	a.Update(WorkspaceSwitchedMsg{TeamID: "T1", UserID: "Uself", Channels: []sidebar.ChannelItem{item}})
	a.Update(ChannelSelectedMsg{ID: item.ID, Name: item.Name, Type: item.Type})
	return a
}

func requireChatStatus(t *testing.T, a *App, want ChatStatus) {
	t.Helper()
	if got := a.ChatStatus(); got != want {
		t.Errorf("ChatStatus() = %+v, want %+v", got, want)
	}
}

func TestChatStatus_ConversationScope(t *testing.T) {
	for _, tc := range []struct {
		kind string
		want ChatStatus
	}{
		{"dm", ChatStatus{Typing: true}},
		{"group_dm", ChatStatus{Typing: true}},
		{"app", ChatStatus{Typing: true}},
		{"channel", ChatStatus{}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			a := chatStatusApp(t, sidebar.ChannelItem{ID: "D1", Name: "chat", Type: tc.kind})
			a.Update(UserTypingMsg{WorkspaceID: "T1", ChannelID: "D1", UserID: "Uself"})
			a.Update(UserTypingMsg{WorkspaceID: "T1", ChannelID: "D2", UserID: "Upeer"})
			a.Update(UserTypingMsg{WorkspaceID: "T1", ChannelID: "D1", ThreadTS: "1.000000", UserID: "Upeer"})
			requireChatStatus(t, a, ChatStatus{})

			a.Update(UserTypingMsg{WorkspaceID: "T1", ChannelID: "D1", UserID: "Upeer"})
			requireChatStatus(t, a, tc.want)
			a.Update(tea.BlurMsg{})
			requireChatStatus(t, a, tc.want)
			a.Update(keyCode(tea.KeyTab)) // sidebar focus, not the visible messages pane
			requireChatStatus(t, a, ChatStatus{})
		})
	}
}

func TestChatStatus_OnlyDrawnFocusedSplitCounts(t *testing.T) {
	a := chatStatusApp(t, sidebar.ChannelItem{ID: "D1", Name: "chat", Type: "dm"})
	a.Update(UserTypingMsg{WorkspaceID: "T1", ChannelID: "D1", UserID: "Upeer"})
	a.Update(keyMod('w', tea.ModCtrl))
	a.Update(keyPress('s'))
	a.Update(ChannelSelectedMsg{ID: "D2", Name: "second chat", Type: "dm"})
	requireChatStatus(t, a, ChatStatus{})

	a.Update(UserTypingMsg{WorkspaceID: "T1", ChannelID: "D2", UserID: "Uother"})
	requireChatStatus(t, a, ChatStatus{Typing: true})
	a.Update(tea.WindowSizeMsg{Width: 200, Height: 2})
	requireChatStatus(t, a, ChatStatus{})
}

func TestChatStatus_DMUnreadFollowsReadStateSnapshot(t *testing.T) {
	item := sidebar.ChannelItem{ID: "D1", Name: "chat", Type: "dm"}
	a := chatStatusApp(t, item)
	state := map[string]core.ReadState{}
	wireUnreadReaders(a, func() map[string]core.ReadState { return state }, nil)

	// The engine already persisted the unread state before delivering the message.
	a.Update(tea.BlurMsg{})
	state["D1"] = core.ReadState{HasUnread: true}
	a.Update(NewMessageMsg{ChannelID: "D1", Message: messages.MessageItem{TS: "2.000000", UserID: "Upeer"}})
	requireChatStatus(t, a, ChatStatus{Unread: true})

	a.Update(tea.FocusMsg{})
	delete(state, "D1")
	// The projection sees only the published UI snapshot, not an unannounced DB change.
	requireChatStatus(t, a, ChatStatus{Unread: true})
	a.Update(ChannelMarkedRemoteMsg{ChannelID: "D1", TS: "2.000000"})
	requireChatStatus(t, a, ChatStatus{})

	state["D1"] = core.ReadState{HasUnread: true}
	a.Update(ReadStateChangedMsg{})
	requireChatStatus(t, a, ChatStatus{Unread: true})
	a.Update(UserTypingMsg{WorkspaceID: "T1", ChannelID: "D1", UserID: "Upeer"})
	requireChatStatus(t, a, ChatStatus{Typing: true, Unread: true})
	for _, team := range []string{"T2", "T1"} {
		a.Update(WorkspaceSwitchedMsg{TeamID: team, UserID: "Uself", Channels: []sidebar.ChannelItem{item}})
		a.Update(ChannelSelectedMsg{ID: item.ID, Name: item.Name, Type: item.Type})
		requireChatStatus(t, a, ChatStatus{})
	}
	a.Update(UserTypingMsg{WorkspaceID: "T2", ChannelID: "D1", UserID: "Upeer"})
	requireChatStatus(t, a, ChatStatus{})
}

func TestChatStatus_ThreadUsesDrawnPanelIdentity(t *testing.T) {
	a := chatStatusApp(t, sidebar.ChannelItem{ID: "D1", Name: "chat", Type: "dm"})
	const parent = "1.000000"
	a.Update(ThreadsListLoadedMsg{TeamID: "T1", Summaries: []core.ThreadSummary{
		{ChannelID: "C2", ThreadTS: parent, ParentTS: parent},
		{ChannelID: "D1", ThreadTS: parent, ParentTS: parent, Unread: true},
	}})
	a.Update(ThreadsViewActivatedMsg{})
	a.Update(UserTypingMsg{WorkspaceID: "T1", ChannelID: "D1", UserID: "Upeer"})
	a.Update(keyCode(tea.KeyTab)) // focus the thread opened from the Threads list
	a.Update(UserTypingMsg{WorkspaceID: "T1", ChannelID: "D1", ThreadTS: parent, UserID: "Upeer"})
	a.Update(atlasStatus("C2", "2.000000", "Thinking"))
	requireChatStatus(t, a, ChatStatus{})

	a.Update(UserTypingMsg{WorkspaceID: "T1", ChannelID: "C2", ThreadTS: parent, UserID: "Upeer"})
	a.Update(atlasStatus("C2", parent, "Thinking"))
	requireChatStatus(t, a, ChatStatus{Thread: true, Typing: true, Working: true})

	preview := imgpkg.NewLoadingPreview("image.png", 1, 0)
	a.preview.Open(&preview, "C2", parent, 0)
	requireChatStatus(t, a, ChatStatus{})
	a.Update(keyCode(tea.KeyEscape))
	requireChatStatus(t, a, ChatStatus{Thread: true, Typing: true, Working: true})
	a.Update(keyMod(tea.KeyTab, tea.ModShift)) // focus the Threads list; resize hides the open thread
	a.Update(tea.WindowSizeMsg{Width: 76, Height: 30})
	requireChatStatus(t, a, ChatStatus{})
	a.Update(ActivityViewActivatedMsg{})
	requireChatStatus(t, a, ChatStatus{})
}

func TestChatStatus_ThreadUnreadUsesReplayAndPendingReply(t *testing.T) {
	a := chatStatusApp(t, sidebar.ChannelItem{ID: "D1", Name: "chat", Type: "dm"})
	const channel, parent = "C2", "1.000000"
	a.Update(ThreadsListLoadedMsg{TeamID: "T1", Summaries: []core.ThreadSummary{
		{ChannelID: channel, ThreadTS: parent, ParentTS: parent, LastReplyTS: "2.000000"},
	}})
	a.Update(ThreadsViewActivatedMsg{})
	a.Update(keyCode(tea.KeyTab))
	a.Update(ThreadRepliesLoadedMsg{ThreadTS: parent, FromCache: true, Replies: []messages.MessageItem{
		{TS: "2.000000", ThreadTS: parent, UserID: "Upeer"},
	}})
	wantUnread := ChatStatus{Thread: true, Unread: true}

	a.Update(MessageMarkedUnreadMsg{ChannelID: channel, ThreadTS: parent, BoundaryTS: parent})
	requireChatStatus(t, a, wantUnread)
	a.Update(ThreadMarkedLocalMsg{ChannelID: channel, ThreadTS: parent, TS: "2.000000"})
	// The on-screen landmark may persist after our own mark succeeds.
	requireChatStatus(t, a, ChatStatus{})

	a.Update(NewMessageMsg{ChannelID: channel, Message: messages.MessageItem{TS: "3.000000", ThreadTS: parent, UserID: "Upeer"}})
	a.Update(tea.BlurMsg{})
	requireChatStatus(t, a, ChatStatus{}) // a previously visible reply is not newly unread
	a.Update(NewMessageMsg{ChannelID: channel, Message: messages.MessageItem{TS: "4.000000", ThreadTS: parent, UserID: "Uself"}})
	a.Update(NewMessageMsg{ChannelID: "C3", Message: messages.MessageItem{TS: "5.000000", ThreadTS: parent, UserID: "Upeer"}})
	requireChatStatus(t, a, ChatStatus{})

	a.Update(NewMessageMsg{ChannelID: channel, Message: messages.MessageItem{TS: "6.000000", ThreadTS: parent, UserID: "Upeer"}})
	requireChatStatus(t, a, wantUnread) // before the next threads-list refresh
	a.Update(ThreadMarkedRemoteMsg{ChannelID: channel, ThreadTS: parent, LastRead: "4.000000"})
	requireChatStatus(t, a, wantUnread)
	a.Update(ThreadMarkedRemoteMsg{ChannelID: channel, ThreadTS: parent, LastRead: "6.000000"})
	requireChatStatus(t, a, ChatStatus{})

	a.Update(NewMessageMsg{ChannelID: channel, Message: messages.MessageItem{TS: "7.000000", ThreadTS: parent, UserID: "Upeer"}})
	requireChatStatus(t, a, wantUnread)
	a.Update(tea.FocusMsg{})
	requireChatStatus(t, a, ChatStatus{})
}
