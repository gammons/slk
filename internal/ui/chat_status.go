package ui

import "github.com/gammons/slk/internal/ui/wintree"

// ChatStatus is live activity for one visible chat. The zero value means
// the chat is quiet or no eligible chat is focused.
type ChatStatus struct {
	Thread, Typing, Working, Unread bool
}

type threadChatKey struct {
	channelID, threadTS string
}

// ChatStatus projects the focused thread or direct conversation without
// changing read state or consulting a service. Terminal blur keeps that
// chat in scope so new activity can be shown while the user is away.
func (a *App) ChatStatus() ChatStatus {
	if a.width <= 0 || a.height <= 1 || a.preview.Active() {
		return ChatStatus{}
	}

	switch a.focusedPanel {
	case PanelThread:
		channelID, threadTS := a.threadPanel.ChannelID(), a.threadPanel.ThreadTS()
		if !a.threadVisible || channelID == "" || threadTS == "" {
			return ChatStatus{}
		}
		typing, working := a.typing.chatActivity(channelID, threadTS, a.currentUserID)
		unread := a.chatThreadUnread(channelID, threadTS)
		if !typing && !working && !unread {
			return ChatStatus{}
		}
		var scratch panelLayout
		if a.frameInto(&scratch).ThreadWidth > 0 {
			return ChatStatus{Thread: true, Typing: typing, Working: working, Unread: unread}
		}

	case PanelMessages:
		if a.view != ViewChannels {
			return ChatStatus{}
		}
		ch, ok := a.wins.Channel(a.focusedWin)
		if !ok || ch.ID == "" || (ch.Type != "dm" && ch.Type != "group_dm" && ch.Type != "app") {
			return ChatStatus{}
		}
		typing, working := a.typing.chatActivity(ch.ID, "", a.currentUserID)
		unread := a.unreadChannelIDs[ch.ID]
		if !typing && !working && !unread {
			return ChatStatus{}
		}
		var scratch panelLayout
		frame := a.frameInto(&scratch)
		if frame.MsgWidth == 0 {
			return ChatStatus{}
		}
		if len(a.winModels) > 1 {
			// A terminal shrink can leave a split leaf with zero extent.
			bounds := wintree.Rect{W: frame.MsgWidth + frame.MsgBorder, H: frame.ContentHeight}
			if !chatWindowDrawn(a.wins.Layout(bounds), a.focusedWin) {
				return ChatStatus{}
			}
		}
		return ChatStatus{Typing: typing, Working: working, Unread: unread}
	}
	return ChatStatus{}
}

func chatWindowDrawn(node wintree.LayoutNode, focused wintree.LeafID) bool {
	if node.Rect.W <= 0 || node.Rect.H <= 0 {
		return false
	}
	if node.Leaf {
		return node.ID == focused
	}
	for _, child := range node.Children {
		if chatWindowDrawn(child, focused) {
			return true
		}
	}
	return false
}

func (a *App) chatThreadUnread(channelID, threadTS string) bool {
	pending := a.pendingThreadMark
	if !a.terminalFocused && pending.channelID == channelID && pending.threadTS == threadTS && pending.unreadTS != "" {
		return true
	}
	i, ok := a.threadSummaryIndex[threadChatKey{channelID, threadTS}]
	summaries := a.threadsView.Summaries()
	if !ok || i >= len(summaries) {
		return false
	}
	summary := &summaries[i]
	return summary.ChannelID == channelID && summary.ThreadTS == threadTS && summary.Unread
}

// indexThreadSummaries rebuilds the lookup in the same pass that counts the
// Threads badge. The summary remains authoritative when marks edit it in place.
func (a *App) indexThreadSummaries() int {
	summaries := a.threadsView.Summaries()
	if len(summaries) == 0 {
		a.threadSummaryIndex = nil
		return 0
	}
	if a.threadSummaryIndex == nil {
		a.threadSummaryIndex = make(map[threadChatKey]int, len(summaries))
	} else {
		clear(a.threadSummaryIndex)
	}
	unread := 0
	for i := range summaries {
		summary := &summaries[i]
		a.threadSummaryIndex[threadChatKey{summary.ChannelID, summary.ThreadTS}] = i
		if summary.Unread {
			unread++
		}
	}
	return unread
}
