// internal/ui/reducer_mouse.go
//
// Mouse-router reducer for App.Update (Phase 4m).
//
// Owns the two remaining mouse Update arms that act as multi-panel
// routers:
//
//	tea.MouseWheelMsg  - viewport scroll for the panel under the
//	                     cursor (sidebar, messages pane / threads
//	                     view, thread panel). Decoupled from j/k
//	                     selection. Triggers maybeFetchOlderHistory
//	                     on the messages pane when the viewport
//	                     hits the top.
//	tea.MouseClickMsg  - panel-router: workspace rail (switch
//	                     workspace), sidebar (channel select /
//	                     threads view), messages pane (threads
//	                     click / reaction hit-test / image hit-test
//	                     / drag begin), thread panel (reaction
//	                     hit-test / drag begin).
//
// Free reducer (not controller-absorbed) because both arms route
// across multiple sub-models: the sidebar, messagepane, threadPanel,
// workspaceRail, threadsView, drag controller, workspaceSvc
// service, and reaction toggle helper. No single existing
// controller owns this cross-section.
//
// MouseMotionMsg, MouseReleaseMsg, and autoScrollTickMsg moved to
// dragSelection.Handle in Phase 4c because those three are
// drag-FSM-specific. Click+Wheel are deliberately separated -- they
// orchestrate panel routing and other concerns beyond drag.
package ui

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/ui/compose"
	"github.com/gammons/slk/internal/ui/messages"
)

var reduceMouse reducerFunc = func(a *App, msg tea.Msg) (tea.Cmd, bool) {
	switch m := msg.(type) {
	case tea.MouseWheelMsg:
		return reduceMouseWheel(a, m), true

	case tea.MouseClickMsg:
		if m.Button == tea.MouseMiddle {
			return reduceMiddleClick(a, m), true
		}
		return reduceMouseClick(a, m), true
	}
	return nil, false
}

// reduceMiddleClick pastes into the compose box under the cursor. slk
// copies a drag selection on release, so the terminal's middle-click
// paste is the natural partner; without this it is swallowed by the
// app's mouse reporting and never reaches the terminal.
//
// A click anywhere but a compose box does nothing: middle-clicking a
// message has no text field to paste into.
func reduceMiddleClick(a *App, m tea.MouseClickMsg) tea.Cmd {
	if a.bootstrap.IsLoading() || a.mode.IsModalOverlay() {
		return nil
	}
	// A paste into a composer whose send is in flight would be thrown
	// away when UploadResultMsg resets it.
	if a.compose.Uploading() || a.threadCompose.Uploading() {
		return nil
	}
	panel, _, py, ok := a.panelAt(m.X, m.Y)
	if !ok || py < 0 {
		return nil
	}
	var toThread bool
	switch panel {
	case PanelMessages:
		if a.view != ViewChannels || a.layout.msgComposeTop <= 0 || py < a.layout.msgComposeTop {
			return nil
		}
		// With splits, PanelAt maps the whole region to the focused
		// window; only that window has a composer at msgComposeTop.
		// The same interim guard as left clicks: swallow it.
		if a.wins.Len() > 1 {
			return nil
		}
	case PanelThread:
		if !a.threadVisible || a.layout.threadComposeTop <= 0 || py < a.layout.threadComposeTop {
			return nil
		}
		toThread = true
	default:
		return nil
	}
	want := PanelMessages
	if toThread {
		want = PanelThread
	}
	// A read-only channel composer refuses focus; do not fall through
	// and paste into the thread composer the user was already in.
	if !toThread && a.composeDisabled {
		return toastWithClear(a, a.composeBlockedText(), 2*time.Second)
	}
	// Move focus to the clicked composer first; smartPaste pastes into
	// whichever composer is focused.
	if a.mode != ModeInsert || a.focusedPanel != want {
		focus := a.beginInsertMode(toThread)
		if a.focusedPanel != want {
			return focus
		}
		return tea.Batch(focus, a.smartPaste())
	}
	return a.smartPaste()
}

// reduceMouseWheel handles tea.MouseWheelMsg. Extracted to keep the
// reduceMouse dispatch switch readable.
//
// Wheel notches scroll the viewport of the panel under the cursor,
// regardless of which panel currently has keyboard focus. In the
// messages pane the selected-message cursor follows the scroll,
// clamping to the nearest visible message (see viewInternal's
// cursor-clamp step). The sidebar/threads panels keep their own
// scroll/selection coupling.
func reduceMouseWheel(a *App, m tea.MouseWheelMsg) tea.Cmd {
	if a.bootstrap.IsLoading() {
		return nil
	}
	// Drain any pending held-key scroll so the wheel scroll applies on
	// top of the up-to-date viewport/selection (see coalesceContentScroll).
	a.flushScrollCoalesce()
	var up bool
	switch m.Button {
	case tea.MouseWheelUp:
		up = true
	case tea.MouseWheelDown:
		up = false
	default:
		return nil
	}
	// When a modal overlay is open it owns the screen, so the wheel
	// must scroll the items inside the modal rather than the panel
	// under the cursor on the main tab behind it. We replay each
	// wheel notch as the modal's own up/down navigation through
	// dispatchModeKey -- the exact path the arrow keys take -- so
	// every modal scrolls correctly without a bespoke per-modal
	// wheel API, and the wheel never leaks through to the main tab.
	if a.mode.IsModalOverlay() {
		return scrollActiveModal(a, up)
	}
	// A wheel notch over an open emoji popup moves its highlight, not
	// the pane behind it.
	if a.mode == ModeInsert {
		if panel, px, py, ok := a.panelAt(m.X, m.Y); ok {
			if c, _, ok := a.composerPopupRow(panel, px, py); ok && c.ScrollEmojiPopup(up) {
				return nil
			}
		}
	}
	// Lines moved per wheel notch -- configured via
	// [appearance].mouse_wheel_lines (default 3, matches typical
	// terminal behavior). Each pane's View() clamps its cursor to
	// the visible window after a wheel scroll, so the next j/k
	// continues from a row on screen rather than snapping back to
	// the row selected before the scroll.
	wheelLinesPerNotch := a.mouseWheelLines
	if wheelLinesPerNotch < 1 {
		wheelLinesPerNotch = 1
	}
	x := m.X
	switch {
	case x < a.layout.RailWidth():
		// Workspace rail: no scroll here.
		return nil
	case a.sidebarVisible && x < a.layout.SidebarEnd():
		if up {
			a.sidebar.ScrollUp(wheelLinesPerNotch)
		} else {
			a.sidebar.ScrollDown(wheelLinesPerNotch)
		}
		return nil
	case x < a.layout.MsgEnd():
		if a.view == ViewThreads {
			if up {
				a.threadsView.ScrollUp(wheelLinesPerNotch)
			} else {
				a.threadsView.ScrollDown(wheelLinesPerNotch)
			}
			// No openSelectedThreadCmd here: pure viewport scroll
			// does not change the highlighted thread card.
			return nil
		}
		if a.view == ViewDrafts {
			if up {
				a.draftsView.ScrollUp(wheelLinesPerNotch)
			} else {
				a.draftsView.ScrollDown(wheelLinesPerNotch)
			}
			return nil
		}
		if a.view == ViewActivity {
			if up {
				a.activityView.ScrollUp(wheelLinesPerNotch)
			} else {
				a.activityView.ScrollDown(wheelLinesPerNotch)
			}
			return nil
		}
		if a.view == ViewAppHome {
			if up {
				a.appHome.ScrollUp(wheelLinesPerNotch)
			} else {
				a.appHome.ScrollDown(wheelLinesPerNotch)
			}
			return nil
		}
		if up {
			a.messagepane.ScrollUp(wheelLinesPerNotch)
			// Backfill older history when the viewport hits the
			// top (selection-based AtTop check moved to handleUp).
			return a.maybeFetchOlderHistory(a.messagepane.ViewportAtTop())
		}
		a.messagepane.ScrollDown(wheelLinesPerNotch)
		return nil
	case a.threadVisible && x < a.layout.ThreadEnd():
		if up {
			a.threadPanel.ScrollUp(wheelLinesPerNotch)
		} else {
			a.threadPanel.ScrollDown(wheelLinesPerNotch)
		}
		return nil
	}
	return nil
}

// scrollActiveModal translates one wheel notch into the active
// modal's up/down navigation, replaying it mouseWheelLines times
// through dispatchModeKey (the same dispatch the arrow keys use).
// Returns the batched cmds the modal handlers produced (usually
// nil for plain navigation). The caller guarantees a modal mode
// is active.
func scrollActiveModal(a *App, up bool) tea.Cmd {
	code := tea.KeyDown
	if up {
		code = tea.KeyUp
	}
	steps := a.mouseWheelLines
	if steps < 1 {
		steps = 1
	}
	var cmds []tea.Cmd
	for i := 0; i < steps; i++ {
		if cmd := dispatchModeKey(a, tea.KeyPressMsg{Code: code}); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	return tea.Batch(cmds...)
}

// reduceMouseClick handles tea.MouseClickMsg. Extracted from the
// reduceMouse dispatch switch because the arm is ~120 lines (four
// panel-router branches: workspace rail, sidebar, messages pane,
// thread panel; each with its own hit-test sequence).
// composerPopupRow maps a pointer in a pane to the open composer
// popup's content row. The popup geometry is window-local; in a split
// the pointer from panelAt is messages-region-local, so translate it
// through the focused window's rect first. The column check keeps a
// wheel in the neighboring window from moving this popup's highlight.
func (a *App) composerPopupRow(panel Panel, px, py int) (*compose.Model, int, bool) {
	var c *compose.Model
	var top, rows int
	switch panel {
	case PanelMessages:
		if a.wins.Len() > 1 {
			rect := a.layout.focusedWinRect
			if rect.W == 0 || px < rect.X || px >= rect.X+rect.W || py < rect.Y || py >= rect.Y+rect.H {
				return nil, 0, false
			}
			py -= rect.Y
		}
		top, rows = a.layout.MsgPopup()
		c = &a.compose
	case PanelThread:
		top, rows = a.layout.ThreadPopup()
		c = &a.threadCompose
	default:
		return nil, 0, false
	}
	if c == nil || rows <= 0 || py < top || py >= top+rows {
		return nil, 0, false
	}
	return c, py - top - 1, true
}

// headerStarClick resolves a click against the header's star glyph,
// split-aware. With one window the glyph hit-tests against the pane's
// chrome directly; with splits, only a click inside the FOCUSED
// window's rect - translated into that window's own chrome - counts,
// so a placeholder window PanelAt maps onto the live pane cannot fire
// it. A hit toggles the star through the same path /star uses.
func (a *App) headerStarClick(screenX, screenY int) (tea.Cmd, bool) {
	if a.preview.Active() || a.view == ViewThreads || a.view == ViewDrafts || a.view == ViewActivity {
		return nil, false
	}
	panel, px, py, ok := a.panelAt(screenX, screenY)
	if !ok || panel != PanelMessages || py < 0 {
		return nil, false
	}
	if a.wins.Len() > 1 {
		rect := a.layout.focusedWinRect
		if rect.W == 0 {
			return nil, false
		}
		m := a.winModels[a.focusedWin]
		if m == nil {
			return nil, false
		}
		// Window-local chrome coordinates: the rect is in
		// region-local columns/rows with the window's border at its
		// edge, and px/py already sit inside the region's borders.
		if !m.HitTestHeaderStar(px-rect.X, py-rect.Y) {
			return nil, false
		}
	} else if !a.messagepane.HitTestHeaderStar(px, py) {
		return nil, false
	}
	starred, _ := a.sidebar.IsItemStarred(a.activeChannelID)
	if cmd := a.setStarredChannel(a.activeChannelID, !starred); cmd != nil {
		return cmd, true
	}
	return toastWithClear(a, "That conversation isn't in the sidebar", 3*time.Second), true
}

func reduceMouseClick(a *App, m tea.MouseClickMsg) tea.Cmd {
	if a.bootstrap.IsLoading() {
		return nil
	}
	if m.Button != tea.MouseLeft {
		return nil
	}
	// When a modal overlay owns the screen, route the click to the
	// modal (select a row / dismiss on outside-click) instead of the
	// main-tab panels behind it. See reducer_modal_click.go.
	if a.mode.IsModalOverlay() {
		return reduceModalClick(a, m)
	}
	// A click sets the selection absolutely (ClickAt below), so any
	// pending held-key scroll moves would be immediately overwritten --
	// discard them rather than apply (and let any in-flight flush tick
	// no-op). Prevents a post-click selection jump when the tick fires.
	a.scrollPending = 0
	x := m.X
	statusHeight := 1
	if m.Y >= a.height-statusHeight {
		return nil // click on status bar, ignore
	}

	// Determine which panel was clicked.
	switch {
	case x < a.layout.RailWidth():
		if a.compose.Uploading() || a.threadCompose.Uploading() {
			return toastWithClear(a, "Upload in progress", 2*time.Second)
		}
		// Workspace rail: clicking a workspace tile switches to
		// that workspace (same code path as the 1-9 keybinds and
		// the workspace finder). The rail has no border above, so
		// the panel-local y is just m.Y.
		item, ok := a.workspaceRail.ClickAt(m.Y)
		if !ok {
			return nil
		}
		if a.workspaceSvc == nil || item.ID == a.workspaceRail.SelectedID() {
			return nil
		}
		return a.switchWorkspace(item.ID)

	case a.sidebarVisible && x < a.layout.SidebarEnd():
		a.focusedPanel = PanelSidebar
		sidebarY := m.Y - 1 // account for top border
		if sidebarY < 0 {
			return nil
		}
		// The "Find a DM..." row opens the workspace people search.
		if a.sidebar.HitTestFindDM(sidebarY) {
			a.sidebar.ClickAt(sidebarY)
			a.openDMFinder()
			return nil
		}
		// The sort control on the Direct Messages header flips the
		// section's order without collapsing it.
		if a.sidebar.HitTestSectionSort(sidebarY, x-a.layout.RailWidth()-1) {
			a.sidebar.ToggleSortDMsByRecency()
			return nil
		}
		if item, ok := a.sidebar.ClickAt(sidebarY); ok {
			return func() tea.Msg {
				return ChannelSelectedMsg{ID: item.ID, Name: item.Name, Type: item.Type}
			}
		}
		// ClickAt returns ok=false for every row that is not a
		// channel: the synthetic Threads and Activity rows and section
		// headers. It has still moved the sidebar's own selection to the
		// clicked row, so dispatch on that -- in the same order as
		// handleEnter, which is the keyboard half of this decision.
		// The two must stay in step: a row that responds to Enter but
		// not to a click reads as a dead row.
		if a.sidebar.IsThreadsSelected() {
			return func() tea.Msg { return ThreadsViewActivatedMsg{} }
		}
		if a.sidebar.IsDraftsSelected() {
			return func() tea.Msg { return DraftsViewActivatedMsg{} }
		}
		if a.sidebar.IsActivitySelected() {
			return func() tea.Msg { return ActivityViewActivatedMsg{} }
		}
		if a.sidebar.IsCatchUpSelected() {
			return a.jumpToUnread(1, false)
		}
		// Section header: expand or collapse it in place, matching the
		// Enter behaviour. Returns false when the selected row is not
		// a header.
		if a.toggleSelectedSection() {
			return nil
		}
		return nil

	case x < a.layout.MsgEnd():
		// The header's star glyph: clicking it toggles the star of the
		// channel on screen, the mouse equivalent of /star and /unstar
		// (star-conversations design §Mouse). Runs before the split
		// guard below: the focused window's header is real content even
		// with splits open, and the hit test is split-aware - it only
		// fires inside the focused window's rect, never on a placeholder
		// window PanelAt would map onto the live pane.
		if cmd, hit := a.headerStarClick(m.X, m.Y); hit {
			return cmd
		}
		// Interim Phase 2 guard: per-window mouse routing lands in
		// Phase 4 (window-management design §6). With splits active,
		// PanelAt still maps the entire messages region to the single
		// live pane, so a click on a placeholder window would start a
		// drag selection in the live channel at bogus coordinates.
		// Swallow clicks (and therefore drags — they can only begin
		// here); mouse-wheel scrolling of the live pane stays enabled.
		if a.wins.Len() > 1 {
			return nil
		}
		// The full-screen image preview replaces the messages pane, but
		// the pane's last hit rects stay cached (View skips the region
		// while the preview is open). A click on the preview image would
		// otherwise hit-test against those hidden rects and open a link
		// or download a file underneath it. The rail and sidebar sit
		// outside the preview and keep working.
		if a.preview.Active() {
			return nil
		}
		a.focusedPanel = PanelMessages
		// In the threads-list view, the messages-pane region
		// renders threadsView, not the channel messages. Route
		// the click through threadsView.ClickAt so the cursor
		// follows the click, then open the highlighted thread
		// (mirrors the mouse-wheel branch above and the j/k/Enter
		// paths). The messagepane drag-selection / reaction /
		// image-hit-test code below operates on the (hidden)
		// channel pane and must not run here.
		if a.view == ViewThreads {
			panel, _, py, ok := a.panelAt(m.X, m.Y)
			if ok && panel == PanelMessages && py >= 0 && a.threadsView.ClickAt(py) {
				return a.openSelectedThreadCmd(false)
			}
			return nil
		}
		// In the Activity view the messages-pane region renders
		// activityView; route the click through activityView.ClickAt so
		// the cursor follows, then open the highlighted item (mirrors
		// the ViewThreads branch and the j/k/Enter paths).
		if a.view == ViewDrafts {
			panel, _, py, ok := a.panelAt(m.X, m.Y)
			if ok && panel == PanelMessages && py >= 0 && a.draftsView.ClickAt(py) {
				return a.openSelectedDraft()
			}
			return nil
		}
		if a.view == ViewActivity {
			panel, px, py, ok := a.panelAt(m.X, m.Y)
			if ok && panel == PanelMessages && py >= 0 {
				// A card's preview carries links; they open before the
				// card's own select/open behavior.
				if url, hit := a.activityView.HitTestLink(py, px); hit {
					return func() tea.Msg { return OpenLinkMsg{URL: url} }
				}
				if a.activityView.ClickAt(py) {
					if it, ok := a.activityView.SelectedItem(); ok {
						team := a.activeTeamID
						return func() tea.Msg { return ActivitySelectedMsg{TeamID: team, Item: it} }
					}
				}
			}
			return nil
		}
		// The App Home view fills the messages region too: a click on one
		// of its buttons presses it (the region focus is set above), any
		// other click leaves the scroll position alone.
		if a.view == ViewAppHome {
			panel, px, py, ok := a.panelAt(m.X, m.Y)
			if !ok || panel != PanelMessages || py < 0 {
				return nil
			}
			if idx, ok := a.appHome.HitAction(py, px); ok {
				return a.clickAppHomeAction(idx)
			}
			return nil
		}
		panel, px, py, ok := a.panelAt(m.X, m.Y)
		if !ok || panel != PanelMessages || py < 0 {
			return nil
		}
		// A click on an emoji autocomplete row inserts that emoji.
		// The popup sits above the compose box and is part of the same
		// bottom region.
		if c, row, ok := a.composerPopupRow(PanelMessages, px, py); ok && c.ClickEmojiRow(row) {
			return nil
		}
		// The compose region: a click there starts composing, the
		// mouse equivalent of `i`. Checked before the content hit
		// tests because the compose rows sit below every message row.
		if a.layout.msgComposeTop > 0 && py >= a.layout.msgComposeTop {
			return a.beginInsertMode(false)
		}
		// Hit-test reactions and inline images first: a click
		// that lands inside a pill toggles the user's reaction;
		// a click inside an image footprint opens the full-screen
		// preview. Either takes precedence over the
		// drag-to-copy selection and the click-to-select-message
		// behavior on this panel. lastHits / lastReactionHits are
		// keyed in pane-local content coordinates (chrome already
		// stripped), so we subtract chromeHeight here, mirroring
		// the convention used by ClickAt / BeginSelectionAt.
		if cmd, hit := a.toggleReactionAt(a.messagepane, a.activeChannelID, a.messagepane.Messages(), px, py); hit {
			return cmd
		}
		if cmd, hit := a.openImagePreviewAt(a.messagepane, a.activeChannelID, px, py); hit {
			return cmd
		}
		if cmd, hit := a.downloadFileAt(a.messagepane, a.activeChannelID, px, py); hit {
			return cmd
		}
		if cmd, hit := a.pressButtonClickAt(a.messagepane, a.activeChannelID, "", px, py); hit {
			return cmd
		}
		if cmd, hit := a.openLinkAt(a.messagepane, px, py); hit {
			return cmd
		}
		a.drag.Begin(PanelMessages, px, py)
		a.messagepane.BeginSelectionAt(py, px)
		// Remember whether this press actually landed on a message
		// row -- MouseReleaseMsg uses this to decide whether a
		// plain click (no drag) should open the message's thread
		// (mirrors pressing Enter on the selected message).
		a.drag.SetClickedMessage(a.messagepane.ClickAt(py))
		return nil

	case a.threadVisible && x < a.layout.ThreadEnd():
		// Same preview guard as the messages branch: the preview covers
		// the thread region too, and its cached hit rects must not
		// react to clicks on the preview image.
		if a.preview.Active() {
			return nil
		}
		a.focusedPanel = PanelThread
		panel, px, py, ok := a.panelAt(m.X, m.Y)
		if !ok || panel != PanelThread || py < 0 {
			return nil
		}
		// The breadcrumb's channel label: clicking it closes the thread and
		// returns to the channel, the mouse equivalent of the hint's esc and
		// the up-level navigation the breadcrumb names. Checked before the
		// content hit tests: the breadcrumb row is chrome above every reply.
		if a.threadPanel.HitTestBreadcrumbChannel(py, px) {
			// An upload in flight refuses the close (CloseThread drops
			// it), so refuse the whole sequence: switching mode first
			// would drop the user out of insert mode with the thread
			// still open. Mirrors the upload guards on every other
			// thread-closing path.
			if a.compose.Uploading() || a.threadCompose.Uploading() {
				return toastWithClear(a, "Upload in progress", 2*time.Second)
			}
			// Same tail as esc out of insert mode: CloseThread handles
			// cancelEdit, and a queued action prompt opens on the way
			// back to normal.
			a.SetMode(ModeNormal)
			a.compose.Blur()
			a.closeThreadByUser()
			return a.tryOpenActionPrompt()
		}

		// The thread pane's emoji popup and compose region, same as the
		// channel pane's above but targeting the thread compose.
		if c, row, ok := a.composerPopupRow(PanelThread, px, py); ok && c.ClickEmojiRow(row) {
			return nil
		}
		if a.layout.threadComposeTop > 0 && py >= a.layout.threadComposeTop {
			return a.beginInsertMode(true)
		}
		// Hit-test reactions and inline images first on the thread
		// pane too.
		if cmd, hit := a.toggleReactionAt(a.threadPanel, a.threadPanel.ChannelID(), a.threadPanel.Replies(), px, py); hit {
			return cmd
		}
		if cmd, hit := a.openImagePreviewAt(a.threadPanel, a.threadPanel.ChannelID(), px, py); hit {
			return cmd
		}
		if cmd, hit := a.downloadFileAt(a.threadPanel, a.threadPanel.ChannelID(), px, py); hit {
			return cmd
		}
		if cmd, hit := a.pressButtonClickAt(a.threadPanel, a.threadPanel.ChannelID(), a.threadPanel.ThreadTS(), px, py); hit {
			return cmd
		}
		if cmd, hit := a.openLinkAt(a.threadPanel, px, py); hit {
			return cmd
		}
		a.drag.Begin(PanelThread, px, py)
		a.threadPanel.BeginSelectionAt(py, px)
		a.threadPanel.ClickAt(py)
		return nil
	}
	return nil
}

// openLinkAt opens the hyperlink at pane-local (px, py) in p, if there
// is one - the mouse equivalent of `o`. Takes precedence over the
// drag-to-copy selection. A file line wins over it: downloadFileAt runs
// first at the call site, since downloading is the more specific intent
// for the line's own span.
func (a *App) openLinkAt(p contentPane, px, py int) (tea.Cmd, bool) {
	contentY := py - p.ChromeHeight()
	if contentY < 0 {
		return nil, false
	}
	if url, ok := p.HitTestLink(contentY, px); ok {
		return func() tea.Msg { return OpenLinkMsg{URL: url} }, true
	}
	return nil, false
}

// pressButtonClickAt presses the Block Kit button at pane-local (px, py)
// in p, if there is one: the click form of b and the button's number.
// threadTS is the thread pane's thread, "" in the channel pane.
func (a *App) pressButtonClickAt(p contentPane, channelID, threadTS string, px, py int) (tea.Cmd, bool) {
	contentY := py - p.ChromeHeight()
	if contentY < 0 {
		return nil, false
	}
	msg, idx, hit := p.HitTestButton(contentY, px)
	if !hit {
		return nil, false
	}
	ref := actionPromptRef{channelID: channelID, ts: msg.TS, threadTS: threadTS}
	return a.pressButtonAt(ref, msg, idx), true
}

// toggleReactionAt toggles the reaction whose pill is at pane-local
// (px, py) in p, if there is one. items are the pane's messages as
// HitTestReaction indexes them (Messages() or Replies()).
func (a *App) toggleReactionAt(p contentPane, channelID string, items []messages.MessageItem, px, py int) (tea.Cmd, bool) {
	if contentY := py - p.ChromeHeight(); contentY >= 0 {
		if idx, emojiName, hit := p.HitTestReaction(contentY, px); hit && emojiName != "" {
			if idx >= 0 && idx < len(items) {
				return a.toggleReactionOnMessageItem(channelID, items[idx], emojiName), true
			}
		}
	}
	return nil, false
}

// openImagePreviewAt opens the full-screen preview of the inline image
// at pane-local (px, py) in p, if there is one.
func (a *App) openImagePreviewAt(p contentPane, channelID string, px, py int) (tea.Cmd, bool) {
	contentY := py - p.ChromeHeight()
	if contentY < 0 {
		return nil, false
	}
	ts, attIdx, hit := p.HitTestImage(contentY, px)
	if !hit {
		return nil, false
	}
	return func() tea.Msg {
		return messages.OpenImagePreviewMsg{Channel: channelID, TS: ts, AttIdx: attIdx}
	}, true
}

// downloadFileAt downloads and opens the file whose "[File]" line is
// at pane-local (px, py) in p, if there is one: the click form of `d`.
func (a *App) downloadFileAt(p contentPane, channelID string, px, py int) (tea.Cmd, bool) {
	contentY := py - p.ChromeHeight()
	if contentY < 0 {
		return nil, false
	}
	ts, attIdx, hit := p.HitTestFile(contentY, px)
	if !hit {
		return nil, false
	}
	msg, ok := a.findMessageInActiveChannel(channelID, ts)
	if !ok || attIdx < 0 || attIdx >= len(msg.Attachments) {
		return nil, false
	}
	att := msg.Attachments[attIdx]
	// The span classifier keys a [File] line by its permalink, not by
	// whether a download URL exists, so a file attachment without one
	// can reach here. Refuse rather than dispatch a download that can
	// only fail; the click then falls through to the link handler.
	if att.DownloadURL == "" {
		return nil, false
	}
	return func() tea.Msg { return DownloadFileMsg{Attachment: att} }, true
}
