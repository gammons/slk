// internal/ui/mode_normal.go
//
// Normal-mode key handler (Phase 5k).
//
// Most of slk's keybindings are dispatched here. Which key does what
// lives in keys.go (DefaultKeyMap) and is shown to the user by the `?`
// help overlay; it is not repeated here, where a copy drifts (#189).
//
// Before the main switch, these sub-states claim the key, in order:
//   - after ctrl+w (WindowPrefix): the key is a window chord
//     (handleWindowChord)
//   - after g (Top): a second g jumps to the top; esc cancels; any
//     other key cancels the chord and is then handled normally
//   - after m (MarkSet) / '/` (JumpMark): the key names the mark to set
//     or jump to (handleMarkChord / handleJumpChord)
//   - reaction nav, while the focused content pane has it active
//     (entered with R, ReactionNav): handleReactionNav takes every
//     key. Left/Right move, Enter toggles the reaction (or opens the
//     picker on the "+" pill), r opens the picker, Esc exits, and any
//     other key is ignored.
//
// Number keys 1-9 have no binding in keys.go; the default arm uses
// them to switch workspaces.
package ui

import (
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/ui/styles"
	"github.com/gammons/slk/internal/ui/themeswitcher"
)

func handleNormalMode(a *App, msg tea.KeyMsg) tea.Cmd {
	// ctrl+w pending sub-state: the next key is a window command
	// (intercepted FIRST, like the reaction-nav sub-states below).
	if a.pendingWinCmd {
		a.pendingWinCmd = false
		a.statusbar.SetHelpHint(a.defaultHelpHint())
		return a.handleWindowChord(msg)
	}

	// `g` pending sub-state: a second `g` completes the vim `gg` chord
	// (jump to top). Esc cancels silently; any other key cancels the
	// chord and is then handled as if it had been pressed on its own.
	if a.pendingTop {
		a.pendingTop = false
		a.statusbar.SetHelpHint(a.defaultHelpHint())
		switch {
		case key.Matches(msg, a.keys.Top):
			return a.handleGoToTop()
		case key.Matches(msg, a.keys.Escape):
			return nil
		}
	}

	// m pending sub-state: the next key names the mark to set
	// (intercepted FIRST, like ctrl+w above).
	if a.pendingMark {
		a.pendingMark = false
		a.statusbar.SetHelpHint(a.defaultHelpHint())
		return a.handleMarkChord(msg)
	}

	// ' pending sub-state: the next key names the mark to jump to.
	if a.pendingJumpMark {
		a.pendingJumpMark = false
		a.statusbar.SetHelpHint(a.defaultHelpHint())
		return a.handleJumpChord(msg)
	}

	// A Home tab fills the messages region in place of the channel: the
	// pane's selection is not on screen, so keys that act on it are
	// ignored rather than acting on a hidden message. b presses the
	// tab's buttons and t returns to messages (both handled below).
	if a.view == ViewAppHome && a.focusedPanel == PanelMessages && a.appHomeMessageOp(msg) {
		return nil
	}

	// Reaction-nav sub-state (intercept before normal keys).
	if p, channelID, ok := a.focusedContentPane(); ok && p.ReactionNavActive() {
		return a.handleReactionNav(p, channelID, msg)
	}

	if a.isMessageOpKey(msg) {
		if cmd, blocked := a.ephemeralSelectionGuard(); blocked {
			return cmd
		}
	}

	switch {
	case key.Matches(msg, a.keys.InsertMode):
		if a.view == ViewDrafts && a.focusedPanel == PanelMessages {
			return toastWithClear(a, "Open a draft to edit it", 2*time.Second)
		}
		if a.view == ViewAppHome && !(a.focusedPanel == PanelThread && a.threadVisible) {
			// The messages region draws the Home tab, which has no
			// composer: every path here (messages, sidebar or rail
			// focus) would type into a hidden box. A visible thread
			// keeps its own composer. Returning to Messages is one key
			// away.
			return toastWithClear(a, "Press t for the messages tab", 2*time.Second)
		}
		// In the Threads view there is no main compose box -- the
		// only way to type is into the right-side thread panel's
		// compose. Force focus there even when the threads list
		// itself was the focused panel. Same for a stacked, narrow
		// layout where the thread is the only content pane drawn
		// (e.g. focus on the sidebar): typing must land where the
		// user can see it, not in a channel compose hidden behind
		// the thread.
		toThread := a.focusedPanel == PanelThread || (a.view == ViewThreads && a.threadVisible) || a.threadDrawnAlone()
		return a.beginInsertMode(toThread)

	case key.Matches(msg, a.keys.CommandMode):
		a.enterCommandMode()

	case key.Matches(msg, a.keys.Escape):
		// An active `/` search absorbs the first Esc: clear it and
		// stop, leaving thread panels / edits untouched. v1
		// limitation: Esc during the in-flight window doesn't cancel
		// a local channel search; acceptable because local FTS is
		// ms-fast — workspace search cancels via modal close instead.
		// The statusbar check covers the no-active-state case where
		// only the "/foo  no matches" segment lingers.
		if a.search != nil || a.statusbar.Search() != "" {
			a.clearActiveSearch()
			return nil
		}
		a.cancelEdit()
		a.SetMode(ModeNormal)
		a.compose.Blur()
		if a.view == ViewAppHome && a.focusedPanel == PanelMessages {
			// Esc leaves the Home tab for the conversation's messages,
			// like the same key leaving insert mode. A thread panel
			// stays open: the two tabs are independent.
			a.view = ViewChannels
			return nil
		}
		if a.threadVisible {
			a.closeThreadByUser()
		}

	case key.Matches(msg, a.keys.WindowPrefix):
		a.pendingWinCmd = true
		a.statusbar.SetHelpHint("ctrl+w …")
		return nil

	case key.Matches(msg, a.keys.SearchMode):
		// With the channel list focused, `/` filters it by name (#410).
		if a.focusedPanel == PanelSidebar && a.sidebarVisible {
			a.beginSidebarFilter()
			return nil
		}
		// Spec scopes `/` to the channel message pane in v1: no-op
		// while the thread panel has focus.
		if a.focusedPanel == PanelThread {
			return nil
		}
		a.searchInput = ""
		a.statusbar.SetSearch("/")
		a.SetMode(ModeSearch)
		return nil

	// n/N match navigation: like `/`, scoped to the channel message
	// pane in v1 — a no-op while the thread panel has focus.
	case key.Matches(msg, a.keys.SearchNext) && a.search != nil && a.focusedPanel != PanelThread:
		return a.searchStep(1)

	case key.Matches(msg, a.keys.SearchPrev) && a.search != nil && a.focusedPanel != PanelThread:
		return a.searchStep(-1)

	case key.Matches(msg, a.keys.WorkspaceSearch):
		a.searchResults.Open()
		a.searchResults.SetCompletions(a.searchCompletions())
		a.SetMode(ModeWorkspaceSearch)
		return nil

	case key.Matches(msg, a.keys.ActivityView):
		// Global toggle for the Activity feed (the desktop client's
		// Cmd+Shift+A). Pressing it in the Activity view returns to the
		// channel view you came from; pressing it anywhere else opens
		// Activity. Mirrors :activity and clicking the sidebar row.
		if a.view == ViewActivity {
			a.view = ViewChannels
			a.sidebar.ClearActiveView()
			if a.activeChannelID != "" {
				a.sidebar.SelectByID(a.activeChannelID)
			}
			a.focusedPanel = PanelMessages
			return nil
		}
		a.sidebar.SelectActivityRow()
		return func() tea.Msg { return ActivityViewActivatedMsg{} }

	case (a.view == ViewAppHome || a.focusedPanel == PanelMessages) && key.Matches(msg, a.keys.AppHome):
		// An app DM with a Home tab: t switches between the tab and the
		// conversation's messages. A conversation without one ignores it.
		return a.toggleAppHome()

	case key.Matches(msg, a.keys.Tab):
		a.FocusNextWrap()

	case key.Matches(msg, a.keys.ShiftTab):
		a.FocusPrev()

	case key.Matches(msg, a.keys.ToggleSidebar):
		a.ToggleSidebar()

	case key.Matches(msg, a.keys.ToggleWorkspaceRail):
		a.ToggleWorkspaceRail()

	case key.Matches(msg, a.keys.SidebarGrow):
		a.sidebar.GrowWidth()
		if a.settings != nil {
			a.settings.SaveSidebarWidth(a.activeTeamID, a.sidebar.Width())
		}

	case key.Matches(msg, a.keys.SidebarShrink):
		a.sidebar.ShrinkWidth()
		if a.settings != nil {
			a.settings.SaveSidebarWidth(a.activeTeamID, a.sidebar.Width())
		}

	case key.Matches(msg, a.keys.ThreadGrow):
		a.stepThreadWidth(threadWidthStep)

	case key.Matches(msg, a.keys.ThreadShrink):
		a.stepThreadWidth(-threadWidthStep)

	case key.Matches(msg, a.keys.ToggleThread):
		a.ToggleThread()

	case key.Matches(msg, a.keys.ToggleFullscreen):
		a.fullscreen = !a.fullscreen
		if a.fullscreen && a.focusedPanel == PanelWorkspace {
			// The rail is not drawn full-screen: move to the sidebar,
			// or the messages pane when the sidebar is hidden.
			a.focusedPanel = PanelMessages
			if a.sidebarVisible {
				a.focusedPanel = PanelSidebar
			}
		}

	case key.Matches(msg, a.keys.NavBack):
		if cmd := a.navigateBack(); cmd != nil {
			return cmd
		}

	case key.Matches(msg, a.keys.NavForward):
		if cmd := a.navigateForward(); cmd != nil {
			return cmd
		}

	case key.Matches(msg, a.keys.Down):
		if cmd := a.handleDown(); cmd != nil {
			return cmd
		}

	case key.Matches(msg, a.keys.Up):
		if cmd := a.handleUp(); cmd != nil {
			return cmd
		}

	case key.Matches(msg, a.keys.Left):
		a.FocusLeft()

	case key.Matches(msg, a.keys.Right):
		a.FocusNext()

	case key.Matches(msg, a.keys.Enter):
		if cmd, ok := a.openForwardedSelected(); ok {
			return cmd
		}
		return a.handleEnter()

	case key.Matches(msg, a.keys.ToggleSection):
		// Space on a sidebar section header toggles its collapsed
		// state; elsewhere it falls through to whatever the focused
		// panel does with a literal space (typically nothing in
		// normal mode).
		if a.focusedPanel == PanelSidebar {
			if a.toggleSelectedSection() {
				return nil
			}
		}

	case key.Matches(msg, a.keys.Top):
		// First half of the `gg` chord; see the pendingTop guard above.
		a.pendingTop = true
		a.statusbar.SetHelpHint("g …")
		return nil

	case key.Matches(msg, a.keys.Bottom):
		if cmd := a.handleGoToBottom(); cmd != nil {
			return cmd
		}

	case key.Matches(msg, a.keys.PageUp):
		return a.scrollFocusedPanel(-a.pageSize())

	case key.Matches(msg, a.keys.PageDown):
		return a.scrollFocusedPanel(a.pageSize())

	case key.Matches(msg, a.keys.HalfPageUp):
		return a.scrollFocusedPanel(-a.halfPageSize())

	case key.Matches(msg, a.keys.HalfPageDown):
		return a.scrollFocusedPanel(a.halfPageSize())

	case key.Matches(msg, a.keys.Help):
		a.openHelpOverlay()

	case key.Matches(msg, a.keys.ThemeSwitcher):
		// Per-workspace scope. Header text shows the current
		// workspace name.
		header := "Theme for " + a.activeTeamName()
		a.themeSwitcher.OpenWithScope(themeswitcher.ScopeWorkspace, header)
		a.themeSwitcher.Highlight(styles.CurrentTheme())
		a.SetMode(ModeThemeSwitcher)
		return nil
	case key.Matches(msg, a.keys.ThemeSwitcherGlobal):
		a.themeSwitcher.OpenWithScope(themeswitcher.ScopeGlobal, "Default theme for new workspaces")
		a.SetMode(ModeThemeSwitcher)
		return nil
	case key.Matches(msg, a.keys.ThemeNext):
		return a.cycleTheme(1)
	case key.Matches(msg, a.keys.ThemePrev):
		return a.cycleTheme(-1)

	case key.Matches(msg, a.keys.PresenceMenu):
		header := a.workspaceNameForActive()
		pres, dndEnabled, dndEnd, _ := a.presence.Status(a.activeTeamID)
		statusText, statusEmoji := a.presence.CustomStatus(a.currentUserID)
		a.presenceMenu.SetCurrentCustomStatus(statusText, statusEmoji)
		a.presenceMenu.SetCurrentStatusEmojiName(a.presence.CustomStatusEmojiName(a.currentUserID))
		a.presenceMenu.SetRecent(a.recentStatuses[a.activeTeamID])
		a.presenceMenu.OpenWith(header, pres, dndEnabled, dndEnd)
		a.SetMode(ModePresenceMenu)
		return a.fetchRecentStatuses()

	case key.Matches(msg, a.keys.FuzzyFinder) || key.Matches(msg, a.keys.FuzzyFinderAlt):
		a.channelFinder.SetUnread(a.sidebar.UnreadChannelIDs())
		a.channelFinder.Open()
		a.SetMode(ModeChannelFinder)

	case key.Matches(msg, a.keys.NewMessage):
		return func() tea.Msg { return EnterNewMessageMsg{} }

	case key.Matches(msg, a.keys.Reaction):
		if p, channelID, ok := a.focusedContentPane(); ok {
			return a.openReactionPicker(p, channelID)
		}

	case key.Matches(msg, a.keys.ReactionNav):
		if p, _, ok := a.focusedContentPane(); ok {
			p.EnterReactionNav()
		}

	case key.Matches(msg, a.keys.ListReactions):
		return a.openReactionsView()

	case key.Matches(msg, a.keys.UserProfile):
		return a.openUserProfile()

	case key.Matches(msg, a.keys.Huddle):
		return cmdHuddle(a, commandArgs{})

	case key.Matches(msg, a.keys.UnfollowThread):
		return cmdUnfollow(a, commandArgs{})

	case key.Matches(msg, a.keys.SaveThread):
		return a.saveThreadToFile()

	case a.view == ViewAppHome && a.focusedPanel == PanelMessages && key.Matches(msg, a.keys.RespondButtons):
		// The messages region draws the Home tab: b presses the tab's
		// buttons rather than a message's.
		return a.openAppHomeActions()

	case key.Matches(msg, a.keys.RespondButtons):
		return a.respondToSelected()

	case key.Matches(msg, a.keys.CopyMessage):
		return a.copyMessageOfSelected()

	case key.Matches(msg, a.keys.CopyPermalink):
		return a.copyPermalinkOfSelected()

	case key.Matches(msg, a.keys.OpenInBrowser):
		return a.openSelectedInBrowser()

	case key.Matches(msg, a.keys.ForwardMessage):
		return a.beginForwardOfSelected()

	case key.Matches(msg, a.keys.Edit):
		return a.beginEditOfSelected()

	case key.Matches(msg, a.keys.Delete):
		return a.beginDeleteOfSelected()

	case key.Matches(msg, a.keys.RemovePreview):
		return a.removePreviewOfSelected()

	case key.Matches(msg, a.keys.OpenPreview):
		return a.openImagePreviewOfSelected()

	case key.Matches(msg, a.keys.LoadImages):
		return a.loadImagesOfSelected()

	case key.Matches(msg, a.keys.OpenLink):
		return a.openLinksOfSelected()

	case key.Matches(msg, a.keys.OpenSlackLink):
		a.slackLinkInput = ""
		a.slackLinkError = ""
		a.SetMode(ModeOpenSlackLink)
		return nil

	case a.view == ViewActivity && key.Matches(msg, a.keys.ActivityUnread):
		return func() tea.Msg { return ActivityToggleUnreadMsg{} }

	case a.view == ViewDrafts && a.focusedPanel == PanelMessages && key.Matches(msg, a.keys.DownloadFile):
		// d deletes the highlighted draft, as it does in :drafts. The
		// channel pane's "download file" binding is the same key, and
		// that pane is not on screen.
		return a.deleteSelectedDraft()

	case key.Matches(msg, a.keys.DownloadFile):
		return a.downloadFilesOfSelected()

	case a.view == ViewActivity && a.focusedPanel == PanelMessages && key.Matches(msg, a.keys.MarkUnread):
		// In the Activity view U toggles the selected item's read
		// state. The channel pane is hidden behind the view, so the
		// arm below would mark a message nobody can see.
		it, ok := a.activityView.SelectedItem()
		if !ok {
			return nil
		}
		return a.setActivityItemRead(it, it.IsUnread)

	case a.view == ViewActivity && a.focusedPanel == PanelMessages && key.Matches(msg, a.keys.ActivityClear):
		return a.clearSelectedActivity()

	case key.Matches(msg, a.keys.MarkUnread):
		return a.markUnreadOfSelected()

	case key.Matches(msg, a.keys.MarkSet):
		a.pendingMark = true
		a.statusbar.SetHelpHint("m…")
		return nil

	case key.Matches(msg, a.keys.JumpToParent):
		return a.jumpToThreadParent()

	case key.Matches(msg, a.keys.JumpMark):
		// With the jump overlay enabled (the default), ' opens the
		// marks list; a letter then jumps immediately from there, so
		// 'a behaves exactly as it does with the overlay suppressed.
		if a.showJumpOverlay {
			cmd := a.openMarksOverlay()
			a.SetMode(ModeMarks)
			return cmd
		}
		a.pendingJumpMark = true
		a.statusbar.SetHelpHint("'…")
		return nil

	case key.Matches(msg, a.keys.NextUnread):
		return a.jumpToUnread(1, false)

	case key.Matches(msg, a.keys.PrevUnread):
		return a.jumpToUnread(-1, false)

	case key.Matches(msg, a.keys.NextMention):
		return a.jumpToMention(1)

	case key.Matches(msg, a.keys.PrevMention):
		return a.jumpToMention(-1)

	case key.Matches(msg, a.keys.Quote):
		return a.quoteSelected()

	case key.Matches(msg, a.keys.CloseThreadView):
		// Lowercase q is "close thread view" when one is open; if
		// no thread panel is visible it's a no-op (Q and Ctrl+C
		// are the quit keys). The vim-style pairing: q closes the
		// transient pane, Q closes the whole app.
		if a.threadVisible {
			a.closeThreadByUser()
		}
		return nil

	case key.Matches(msg, a.keys.QuitConfirm):
		a.openQuitConfirm()
		return nil

	case key.Matches(msg, a.keys.OpenInEditor):
		return a.openMessageInEditor()

	default:
		// Number keys 1-9 switch workspaces.
		keyStr := msg.String()
		if len(keyStr) == 1 && keyStr[0] >= '1' && keyStr[0] <= '9' {
			if a.compose.Uploading() || a.threadCompose.Uploading() {
				return toastWithClear(a, "Upload in progress", 2*time.Second)
			}
			idx := int(keyStr[0] - '1') // 0-indexed
			if idx < len(a.workspaceItems) && a.workspaceSvc != nil {
				if a.workspaceItems[idx].ID != a.workspaceRail.SelectedID() {
					return a.switchWorkspace(a.workspaceItems[idx].ID)
				}
			}
		}
	}
	return nil
}

// jumpToUnread selects and opens the next (dir>0) or previous (dir<0)
// visibly-unread channel relative to the one currently open, wrapping
// around the sidebar. Opening a channel marks it read (ChannelSelectedMsg
// tier logic in reducer_channels), so repeated presses walk-and-clear the
// unread set -- the TUI analogue of the native "all unreads" skim: glance,
// press again, the previous one is already marked read. A no-op with a
// transient status toast when nothing else is unread. keepFocus is as on
// ChannelSelectedMsg.
func (a *App) jumpToUnread(dir int, keepFocus bool) tea.Cmd {
	id, name, chType, ok := a.sidebar.NextUnread(a.activeChannelID, dir)
	if !ok {
		return toastWithClear(a, "No other unread channels", 2*time.Second)
	}
	return a.openSidebarChannel(id, name, chType, keepFocus)
}

// jumpToMention is jumpToUnread for channels with a mention badge
// (@-mentions, broadcasts and unread DMs), so z/Z skip ordinary unread
// traffic.
func (a *App) jumpToMention(dir int) tea.Cmd {
	id, name, chType, ok := a.sidebar.NextMention(a.activeChannelID, dir)
	if !ok {
		return toastWithClear(a, "No other channels with mentions", 2*time.Second)
	}
	return a.openSidebarChannel(id, name, chType, false)
}

// openSidebarChannel selects id in the sidebar and opens it.
func (a *App) openSidebarChannel(id, name, chType string, keepFocus bool) tea.Cmd {
	a.sidebar.SelectByID(id)
	return func() tea.Msg {
		return ChannelSelectedMsg{ID: id, Name: name, Type: chType, KeepFocus: keepFocus}
	}
}
