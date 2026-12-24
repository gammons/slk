package ui

import tea "charm.land/bubbletea/v2"

// threadWidthStep is how far { and } move the thread boundary, the same
// step [ and ] move the sidebar's.
const threadWidthStep = 5

// paneResize is a pane-border drag in progress. pane is PanelSidebar or
// PanelThread, from the width it had when the drag started at column x.
// from is 0 when there is no drag. chosen is threadWidth at the start.
type paneResize struct {
	pane    Panel
	from, x int
	chosen  int
}

// reducePaneResize drags the sidebar's right border and the thread's left
// one when [sidebar] mouse_resize is on: a left press on the border starts
// the drag, motion moves the border with the pointer, release saves the
// width like the [ ] and { } keys do when it changed. It claims mouse
// messages only while it owns the gesture, so clicks elsewhere and
// text-selection drags pass on. A lost release (button let go outside the
// window) ends the drag at the next motion without the button or the next
// press.
var reducePaneResize reducerFunc = func(a *App, msg tea.Msg) (tea.Cmd, bool) {
	switch m := msg.(type) {
	case tea.MouseClickMsg:
		a.resize = paneResize{}
		if !a.mouseResize || m.Button != tea.MouseLeft ||
			a.mode.IsModalOverlay() || a.bootstrap.IsLoading() {
			return nil, false
		}
		a.resize = a.paneResizeAt(m.X, m.Y)
		return nil, a.resize.from != 0
	case tea.MouseMotionMsg:
		if a.resize.from == 0 {
			return nil, false
		}
		if m.Button != tea.MouseLeft {
			a.resize = paneResize{}
			return nil, false
		}
		moved := m.X - a.resize.x
		if a.resize.pane == PanelThread {
			a.setThreadWidth(a.resize.from - moved)
		} else {
			a.sidebar.SetWidth(a.resize.from + moved)
		}
		return nil, true
	case tea.MouseReleaseMsg:
		r := a.resize
		if r.from == 0 {
			return nil, false
		}
		a.resize = paneResize{}
		if r.pane == PanelThread && a.threadWidth == r.from {
			a.threadWidth = r.chosen // dragged back: nothing was chosen
		}
		if a.settings == nil {
			return nil, true
		}
		if r.pane == PanelThread {
			if a.threadWidth != r.chosen {
				a.settings.SaveThreadWidth(a.activeTeamID, a.threadWidth)
			}
		} else if a.sidebar.Width() != r.from {
			a.settings.SaveSidebarWidth(a.activeTeamID, a.sidebar.Width())
		}
		return nil, true
	}
	return nil, false
}

// paneResizeAt returns the drag a press at (x, y) starts, the zero value
// when it is on no resizable border. Full screen draws no boundary.
func (a *App) paneResizeAt(x, y int) paneResize {
	if a.fullscreen || y >= a.height-1 {
		return paneResize{}
	}
	var l panelLayout
	f := a.frameInto(&l)
	switch {
	case f.SidebarWidth > 0 && a.onBoundary(x, l.sidebarEnd):
		return paneResize{pane: PanelSidebar, from: a.sidebar.Width(), x: x}
	case f.MsgWidth > 0 && f.ThreadWidth > 0 && a.onBoundary(x, l.msgEnd):
		return paneResize{pane: PanelThread, from: f.ThreadWidth, x: x, chosen: a.threadWidth}
	}
	return paneResize{}
}

// onBoundary reports whether column x is on the boundary after the band
// ending at end. A band's 2-column border allowance is drawn as a gap
// after its right border, so the boundary is that border, the gap, and
// the next pane's left border at end. Compact panes have neither, which
// leaves the band's last column.
func (a *App) onBoundary(x, end int) bool {
	if a.compact {
		return x == end-1
	}
	return end-3 <= x && x <= end
}

// setThreadWidth makes the thread w columns wide, within the limits that
// keep both panes on screen, and reports whether that changed its width.
// It does nothing unless the thread is drawn beside the messages. A border
// already at its limit keeps the chosen width, which a larger terminal may
// have room for.
func (a *App) setThreadWidth(w int) bool {
	var l panelLayout
	f := a.frameInto(&l)
	if f.MsgWidth == 0 || f.ThreadWidth == 0 || w == f.ThreadWidth {
		return false
	}
	w = min(max(w, minChosenThreadWidth), f.MsgWidth+f.ThreadWidth-minMsgWidth)
	if w == f.ThreadWidth {
		return false
	}
	a.threadWidth = w
	return true
}

// drawnThreadWidth is the thread pane's width this frame, 0 when it is
// not drawn. It differs from threadWidth when that is automatic or does
// not fit the terminal.
func (a *App) drawnThreadWidth() int {
	var l panelLayout
	return a.frameInto(&l).ThreadWidth
}

// stepThreadWidth is setThreadWidth by a relative amount, saved.
func (a *App) stepThreadWidth(by int) {
	if a.setThreadWidth(a.drawnThreadWidth()+by) && a.settings != nil {
		a.settings.SaveThreadWidth(a.activeTeamID, a.threadWidth)
	}
}
