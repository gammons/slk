package ui

import (
	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/thread"
)

// contentPane is what the App does to either message pane: the channel
// pane (messages.Model) and the thread pane (thread.Model). The two
// share their scroll, selection and rendering code (Phase 3), and the
// App's mirror pairs collapse onto this interface. What only one pane
// has (image context, loading, the thread's parent) stays off it.
type contentPane interface {
	SelectedMessage() (messages.MessageItem, bool)
	ReactionNavActive() bool
	EnterReactionNav()
	ExitReactionNav()
	ReactionNavLeft()
	ReactionNavRight()
	SelectedReaction() (emoji string, isPlus bool)
	ChromeHeight() int
	HitTestReaction(row, col int) (idx int, emoji string, ok bool)
	HitTestImage(row, col int) (ts string, attIdx int, ok bool)
	HitTestFile(row, col int) (ts string, attIdx int, ok bool)
	HitTestLink(row, col int) (url string, ok bool)
	HitTestButton(row, col int) (msg messages.MessageItem, idx int, ok bool)
	BeginSelectionAt(y, x int)
	ExtendSelectionAt(y, x int)
	EndSelection() (string, bool)
	ClearSelection()
	ClickAt(y int) bool
	ScrollHintForDrag(y int) int
	ScrollUp(n int)
	ScrollDown(n int)
	// UpdateMessageInPlace applies a message_changed echo to the message
	// with the item's TS; false when the pane does not hold it.
	UpdateMessageInPlace(item messages.MessageItem) bool
	// DraftRenderContext is the render context the draft preview above
	// this pane's compose box draws with: the pane's names, no images.
	DraftRenderContext() *messages.RenderContext
	// DraftRenderOptions are the options it draws with: the body alone,
	// wrapped as this pane wraps userID's messages (avatar or not).
	DraftRenderOptions(userID string) messages.RenderOptions
}

var (
	_ contentPane = (*messages.Model)(nil)
	_ contentPane = (*thread.Model)(nil)
)

// contentPaneFor returns the pane behind panel, or nil.
func (a *App) contentPaneFor(panel Panel) contentPane {
	switch panel {
	case PanelMessages:
		return a.messagepane
	case PanelThread:
		return a.threadPanel
	}
	return nil
}

// focusedContentPane returns the focused message pane and the channel its
// messages belong to (reactions and pickers need it). ok is false when
// neither message pane has focus.
func (a *App) focusedContentPane() (contentPane, string, bool) {
	switch a.focusedPanel {
	case PanelMessages:
		return a.messagepane, a.activeChannelID, true
	case PanelThread:
		return a.threadPanel, a.threadPanel.ChannelID(), true
	}
	return nil, "", false
}

// channelPaneBehindList reports whether the focused messages panel shows
// a list view (Activity, Threads, Drafts) drawn over the channel pane.
// focusedContentPane still returns the channel pane then, and its
// selection is a message the user cannot see: keys that act on the
// selected message (b, B) must refuse it. A focused thread pane is on
// screen beside such a list, so it is not covered.
func (a *App) channelPaneBehindList() bool {
	if a.focusedPanel != PanelMessages {
		return false
	}
	switch a.view {
	case ViewActivity, ViewThreads, ViewDrafts:
		return true
	}
	return false
}

// selectedThreadTS is the thread the selected message belongs to, for a
// permalink: the thread pane's parent when that pane has focus, else the
// channel message's own thread_ts (set on a parent, where it equals its
// ts, and on a reply also sent to the channel). Empty when nothing is
// selected or the message is in no thread.
func (a *App) selectedThreadTS() ids.ThreadTS {
	p, _, ok := a.focusedContentPane()
	if !ok {
		return ""
	}
	msg, ok := p.SelectedMessage()
	if !ok {
		return ""
	}
	if a.focusedPanel == PanelThread {
		if ts := a.threadPanel.ThreadTS(); ts != "" {
			return ids.ThreadTS(ts)
		}
	}
	return ids.ThreadTS(msg.ThreadTS)
}

// selectedThread is the thread an action on "this thread" means: the
// focused thread pane's, the highlighted Threads or Activity row's, or
// the one the selected channel message is in or would start. Both results
// are empty when none of those is on screen.
func (a *App) selectedThread() (ids.ChannelID, ids.ThreadTS) {
	switch {
	case a.focusedPanel == PanelThread:
		return ids.ChannelID(a.threadPanel.ChannelID()), ids.ThreadTS(a.threadPanel.ThreadTS())
	case a.focusedPanel != PanelMessages:
		return "", ""
	case a.view == ViewThreads:
		sum, _ := a.threadsView.SelectedSummary()
		return ids.ChannelID(sum.ChannelID), ids.ThreadTS(sum.ThreadTS)
	case a.view == ViewActivity:
		it, _ := a.activityView.SelectedItem()
		return ids.ChannelID(it.ChannelID), ids.ThreadTS(it.ThreadTS)
	case a.view != ViewChannels:
		return "", ""
	}
	msg, ok := a.messagepane.SelectedMessage()
	if !ok || msg.Ephemeral {
		return "", ""
	}
	if msg.ThreadTS != "" {
		return ids.ChannelID(a.activeChannelID), ids.ThreadTS(msg.ThreadTS)
	}
	return ids.ChannelID(a.activeChannelID), ids.ThreadTS(msg.TS)
}
