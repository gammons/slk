// internal/ui/panellayout.go
//

// Per-frame layout geometry + mouse hit-testing.
//
// Phase 2j of the SOLID refactor of internal/ui/app.go: extracts the
// seven layout fields (layoutRailWidth, layoutSidebarEnd, layoutMsgEnd,
// layoutThreadEnd, layoutMsgHeight, layoutSidebarHeight,
// layoutThreadHeight) and the panelAt hit-test method out of App.
//
// Layout is a two-step dance with View():
//
//  1. View calls Compute(...) at frame start. Compute resolves the
//     per-pane widths/borders for the current terminal size and
//     visibility flags, stores the resulting horizontal bands for
//     subsequent PanelAt calls, and returns a panelLayoutFrame the
//     caller uses to drive rendering.
//
//  2. As each pane renders, it calls SetSidebarHeight / SetMsgHeight /
//     SetThreadHeight with the chrome-stripped content height. These
//     feed PageHeight() which pageSize / halfPageSize consult.
//
// Stacking: when a thread is open and there is room for the messages
// pane (≥40 cols) AND an 80-col thread pane (or the narrower width
// chosen for it) side by side, both are drawn. Otherwise the two stack:
// only one is drawn, across the whole content area, and the caller's
// threadFront decides which. Compute is pure geometry; App.threadInFront
// owns the focus rule.
//
// Full screen: ComputeFullscreen draws one pane across the whole terminal, rail
// included; App.fullscreenPanel picks which.
package ui

import (
	"github.com/gammons/slk/internal/ui/wintree"
)

// panelLayout owns the per-frame layout state.
type panelLayout struct {
	// Horizontal bands set by Compute, used for mouse hit-testing.
	// Each "End" is the exclusive upper bound of the band starting
	// where the previous one left off.
	railWidth  int
	sidebarEnd int // railWidth + sidebarWidth + sidebarBorder
	msgEnd     int // sidebarEnd + msgWidth + msgBorder
	threadEnd  int // msgEnd + threadWidth + threadBorder (or msgEnd if hidden)

	// Per-pane content heights set during pane rendering, used by
	// pageSize / halfPageSize. Subtract any chrome (borders, headers,
	// compose box) — these are the heights of the SCROLLABLE region
	// only.
	sidebarHeight int
	msgHeight     int
	threadHeight  int

	// Compose-region tops, in pane rows (row 0 is the pane's top
	// border), set by whichever pane renderer draws a compose box and
	// reset at the top of every View. 0 means "not drawn this frame";
	// the mouse router turns a click at or below the top into insert
	// mode, the click equivalent of `i`.
	msgComposeTop    int
	threadComposeTop int
	// Composer popup geometry for the frame, in the same pane rows:
	// top is the popup's first border row, rows its rendered height.
	// Zero rows means no popup.
	msgPopupTop     int
	msgPopupRows    int
	threadPopupTop  int
	threadPopupRows int
	// focusedWinRect is the focused split window's rect this frame, in
	// messages-region-local coordinates, set by the window renderer and
	// reset with the compose regions. Zero (W == 0) when no split is
	// open - the single-window path never records one.
	focusedWinRect wintree.Rect
}

// ResetComposeRegions clears both compose-region tops and the focused
// window's rect. App.View calls it before rendering so a pane that
// stops drawing its compose (the threads view replaces the channel
// pane) or a closed split leaves no stale region behind.
func (l *panelLayout) ResetComposeRegions() {
	l.msgComposeTop, l.threadComposeTop = 0, 0
	l.msgPopupTop, l.msgPopupRows = 0, 0
	l.threadPopupTop, l.threadPopupRows = 0, 0
	l.focusedWinRect = wintree.Rect{}
}

// SetMsgPopup records the composer popup's first row and height for
// the channel pane, in pane rows.
func (l *panelLayout) SetMsgPopup(top, rows int) { l.msgPopupTop, l.msgPopupRows = top, rows }

// SetThreadPopup records the composer popup's first row and height for
// the thread pane.
func (l *panelLayout) SetThreadPopup(top, rows int) { l.threadPopupTop, l.threadPopupRows = top, rows }

// MsgPopup returns the channel composer popup's first row and height.
func (l *panelLayout) MsgPopup() (top, rows int) { return l.msgPopupTop, l.msgPopupRows }

// ThreadPopup returns the thread composer popup's first row and height.
func (l *panelLayout) ThreadPopup() (top, rows int) { return l.threadPopupTop, l.threadPopupRows }

// SetMsgComposeTop records where the channel pane's compose region
// begins this frame. row is in pane rows, 1-based past the top border.
func (l *panelLayout) SetMsgComposeTop(row int) { l.msgComposeTop = row }

// SetFocusedWinRect records where the focused split window's rect
// lands this frame, in messages-region-local coordinates (the same
// frame the window renderer's Layout bounds use). The mouse router
// translates clicks into it for hit tests that must not fire on a
// placeholder window PanelAt maps onto the live pane.
func (l *panelLayout) SetFocusedWinRect(r wintree.Rect) { l.focusedWinRect = r }

// SetThreadComposeTop records where the thread pane's compose region
// begins this frame, in the same frame as SetMsgComposeTop.
func (l *panelLayout) SetThreadComposeTop(row int) { l.threadComposeTop = row }

func newPanelLayout() *panelLayout { return &panelLayout{} }

// panelLayoutFrame is the per-frame output of Compute. The caller
// (App.View) uses these widths/borders to drive panel rendering.
type panelLayoutFrame struct {
	RailWidth     int
	SidebarWidth  int
	SidebarBorder int
	MsgWidth      int
	MsgBorder     int
	ThreadWidth   int
	ThreadBorder  int
	ContentHeight int // height minus the 1-row status bar
}

const (
	// minMsgWidth is what the messages keep beside a thread.
	minMsgWidth = 40
	// minThreadWidth is the least the automatic thread width gives, and
	// minChosenThreadWidth the least a chosen one may be.
	minThreadWidth       = 80
	minChosenThreadWidth = 40
)

// Compute resolves the per-frame layout. Stores the resulting
// horizontal bands so subsequent PanelAt calls reflect the new layout.
//
// Width algorithm:
//   - rail consumes railWidth (caller supplies; comes from
//     workspaceRail.Width()).
//   - sidebar, when visible, consumes sidebarWidth + 2 cols of border.
//   - thread, when visible and there is room for both panes, consumes
//     max(35% of (width - rail - sidebar), 80) plus 2 cols of border,
//     capped so messages keeps 40. A chosen width (threadPref, 0 for
//     none) replaces the 35%, and the 80 when it is below that, down
//     to 40. Without room, the panes stack and only the front one
//     (threadFront) is drawn, across the whole area.
//   - whichever pane is drawn — messages side by side, or whichever
//     pane is in front when stacked — consumes whatever's left, with
//     a floor of 10.
//
// Border bits are 2 cols on each non-rail pane (1 col left + 1 col
// right rounded border).
func (l *panelLayout) Compute(width, height, railWidth, sidebarWidth, threadPref int, sidebarVisible, threadVisible, threadFront, compact bool) panelLayoutFrame {
	const (
		statusHeight = 1
		floorPaneW   = 10
	)
	paneBorder := 2
	if compact {
		paneBorder = 0
	}
	contentHeight := height - statusHeight

	sbWidth := 0
	sbBorder := 0
	if sidebarVisible {
		sbWidth = sidebarWidth
		sbBorder = paneBorder
	}
	msgAreaWidth := width - railWidth - sbWidth - sbBorder

	wantThreadW, minThreadW := max(msgAreaWidth*35/100, minThreadWidth), minThreadWidth
	if threadPref > 0 {
		wantThreadW = max(threadPref, minChosenThreadWidth)
		minThreadW = min(wantThreadW, minThreadWidth)
	}

	var hasMsg, hasThread bool
	var msgWidth, msgBorder, threadWidth, threadBorder int
	switch {
	case !threadVisible:
		msgWidth, msgBorder, hasMsg = msgAreaWidth-paneBorder, paneBorder, true
	case msgAreaWidth-2*paneBorder >= minMsgWidth+minThreadW:
		threadWidth = min(wantThreadW, msgAreaWidth-2*paneBorder-minMsgWidth)
		threadBorder, msgBorder = paneBorder, paneBorder
		hasThread, hasMsg = true, true
		msgWidth = msgAreaWidth - msgBorder - threadWidth - threadBorder
	case threadFront:
		threadWidth, threadBorder, hasThread = msgAreaWidth-paneBorder, paneBorder, true
	default:
		msgWidth, msgBorder, hasMsg = msgAreaWidth-paneBorder, paneBorder, true
	}
	if hasMsg {
		msgWidth = max(msgWidth, floorPaneW)
	}
	if hasThread {
		threadWidth = max(threadWidth, floorPaneW)
	}

	// Bands for PanelAt and the mouse routers. A pane that is not drawn
	// has a zero-width band, so its range can never match.
	l.railWidth = railWidth
	l.sidebarEnd = railWidth + sbWidth + sbBorder
	l.msgEnd = l.sidebarEnd + msgWidth + msgBorder
	l.threadEnd = l.msgEnd + threadWidth + threadBorder

	return panelLayoutFrame{
		RailWidth:     railWidth,
		SidebarWidth:  sbWidth,
		SidebarBorder: sbBorder,
		MsgWidth:      msgWidth,
		MsgBorder:     msgBorder,
		ThreadWidth:   threadWidth,
		ThreadBorder:  threadBorder,
		ContentHeight: contentHeight,
	}
}

// ComputeFullscreen is Compute for the full-screen layout (the `f` key):
// pane (PanelSidebar, PanelMessages or PanelThread) is the only one
// drawn, across the whole width, with no workspace rail. The other
// bands collapse to zero width so PanelAt routes every click to pane.
// compact drops the border allowance, as in Compute.
func (l *panelLayout) ComputeFullscreen(width, height int, pane Panel, compact bool) panelLayoutFrame {
	const (
		statusHeight = 1
		floorPaneW   = 10
	)
	paneBorder := 2
	if compact {
		paneBorder = 0
	}
	f := panelLayoutFrame{ContentHeight: height - statusHeight}
	paneW := max(width-paneBorder, floorPaneW)
	switch pane {
	case PanelSidebar:
		f.SidebarWidth, f.SidebarBorder = paneW, paneBorder
	case PanelThread:
		f.ThreadWidth, f.ThreadBorder = paneW, paneBorder
	default:
		f.MsgWidth, f.MsgBorder = paneW, paneBorder
	}

	l.railWidth = 0
	l.sidebarEnd = f.SidebarWidth + f.SidebarBorder
	l.msgEnd = l.sidebarEnd + f.MsgWidth + f.MsgBorder
	l.threadEnd = l.msgEnd + f.ThreadWidth + f.ThreadBorder
	return f
}

// PanelAt classifies the (x, y) coordinate into the panel under the
// cursor and returns pane-local content coordinates (after subtracting
// layout offsets and the 1-row top border). ok=false means the cursor
// is outside the messages/thread panes (status bar, rail, sidebar, or
// past the rightmost band) — drag selection is not supported there.
//
// sidebarVisible / threadVisible are passed defensively: with bands
// set by Compute they're redundant (hidden panes have collapsed bands),
// but accepting them preserves the original behavior when callers feed
// in stale bands or directly seed layout state (Phase 0 tests do this).
func (l *panelLayout) PanelAt(x, y, height int, sidebarVisible, threadVisible bool) (panel Panel, paneX, paneY int, ok bool) {
	if y >= height-1 {
		return PanelWorkspace, 0, 0, false // status bar
	}
	switch {
	case x < l.railWidth:
		return PanelWorkspace, 0, 0, false
	case sidebarVisible && x < l.sidebarEnd:
		return PanelSidebar, 0, 0, false
	case x < l.msgEnd:
		// Messages pane content: subtract the message-pane left edge
		// (after sidebar) and account for the panel's top border (1 row).
		return PanelMessages, x - l.sidebarEnd - 1, y - 1, true
	case threadVisible && x < l.threadEnd:
		return PanelThread, x - l.msgEnd - 1, y - 1, true
	}
	return PanelWorkspace, 0, 0, false
}

// PageHeight returns the cached content height of the given panel
// (populated during render via SetSidebarHeight / SetMsgHeight /
// SetThreadHeight). Returns 0 for PanelWorkspace; callers should
// floor that to a sane minimum.
func (l *panelLayout) PageHeight(panel Panel) int {
	switch panel {
	case PanelSidebar:
		return l.sidebarHeight
	case PanelMessages:
		return l.msgHeight
	case PanelThread:
		return l.threadHeight
	}
	return 0
}

// SetSidebarHeight records the sidebar pane's chrome-stripped content
// height for subsequent PageHeight queries.
func (l *panelLayout) SetSidebarHeight(h int) { l.sidebarHeight = h }

// SetMsgHeight records the messages pane's chrome-stripped content
// height.
func (l *panelLayout) SetMsgHeight(h int) { l.msgHeight = h }

// SetThreadHeight records the thread pane's chrome-stripped content
// height.
func (l *panelLayout) SetThreadHeight(h int) { l.threadHeight = h }

// RailWidth / SidebarEnd / MsgEnd / ThreadEnd are read by mouse
// click/wheel handlers that route to the correct panel via a parallel
// if/else chain (currently not unified with PanelAt; that's a Phase 4
// reducer concern).
func (l *panelLayout) RailWidth() int  { return l.railWidth }
func (l *panelLayout) SidebarEnd() int { return l.sidebarEnd }
func (l *panelLayout) MsgEnd() int     { return l.msgEnd }
func (l *panelLayout) ThreadEnd() int  { return l.threadEnd }
