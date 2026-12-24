package ui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ui/sidebar"
)

func newResizeApp(t *testing.T, enabled bool) *App {
	t.Helper()
	a := newTestApp(t, withSize(160, 40),
		withChannels(sidebar.ChannelItem{ID: "C1", Name: "general", Type: "channel"}), withRender())
	a.SetSidebarStyle(SidebarStyle{MouseResize: enabled})
	return a
}

func TestSidebarResize_DragMovesTheBorder(t *testing.T) {
	a := newResizeApp(t, true)
	before := a.sidebar.Width()
	border := a.layout.SidebarEnd() - 1

	a.Update(tea.MouseClickMsg{X: border, Y: 5, Button: tea.MouseLeft})
	a.Update(tea.MouseMotionMsg{X: border + 10, Y: 5, Button: tea.MouseLeft})
	a.Update(tea.MouseReleaseMsg{X: border + 10, Y: 5, Button: tea.MouseLeft})
	_ = a.View()

	if got := a.sidebar.Width(); got != before+10 {
		t.Fatalf("width after a 10-column drag = %d, want %d", got, before+10)
	}
	if got := a.layout.SidebarEnd() - 1; got != border+10 {
		t.Errorf("border at %d, want it under the pointer at %d", got, border+10)
	}
	if a.resize.from != 0 {
		t.Error("release left the resize gesture active")
	}
}

func TestSidebarResize_OffByDefault(t *testing.T) {
	a := newResizeApp(t, false)
	before := a.sidebar.Width()
	border := a.layout.SidebarEnd() - 1

	a.Update(tea.MouseClickMsg{X: border, Y: 5, Button: tea.MouseLeft})
	a.Update(tea.MouseMotionMsg{X: border + 10, Y: 5, Button: tea.MouseLeft})
	a.Update(tea.MouseReleaseMsg{X: border + 10, Y: 5, Button: tea.MouseLeft})

	if got := a.sidebar.Width(); got != before {
		t.Errorf("width changed to %d with mouse_resize off", got)
	}
}

// TestSidebarResize_LostReleaseEndsTheDrag: a release outside the window
// never arrives; the next motion without the button ends the drag, so a
// later text-selection drag doesn't resize the sidebar.
func TestSidebarResize_LostReleaseEndsTheDrag(t *testing.T) {
	a := newResizeApp(t, true)
	before := a.sidebar.Width()
	border := a.layout.SidebarEnd() - 1

	a.Update(tea.MouseClickMsg{X: border, Y: 5, Button: tea.MouseLeft})
	a.Update(tea.MouseMotionMsg{X: border + 4, Y: 5})
	a.Update(tea.MouseMotionMsg{X: border + 10, Y: 8, Button: tea.MouseLeft})

	if got := a.sidebar.Width(); got != before || a.resize.from != 0 {
		t.Errorf("width %d (want %d), gesture from %d after the release was lost", got, before, a.resize.from)
	}
}

func TestSidebarResize_SavesOnlyAChangedWidth(t *testing.T) {
	a := newResizeApp(t, true)
	var saved []int
	wireWidthSaver(a, func(w int) { saved = append(saved, w) })
	border := a.layout.SidebarEnd() - 1

	a.Update(tea.MouseClickMsg{X: border, Y: 5, Button: tea.MouseLeft})
	a.Update(tea.MouseReleaseMsg{X: border, Y: 5, Button: tea.MouseLeft})
	if len(saved) != 0 {
		t.Fatalf("a plain click on the border saved %v", saved)
	}
	a.Update(tea.MouseClickMsg{X: border, Y: 5, Button: tea.MouseLeft})
	a.Update(tea.MouseMotionMsg{X: border + 3, Y: 5, Button: tea.MouseLeft})
	a.Update(tea.MouseReleaseMsg{X: border + 3, Y: 5, Button: tea.MouseLeft})
	if want := []int{a.sidebar.Width()}; len(saved) != 1 || saved[0] != want[0] {
		t.Errorf("saved %v after a 3-column drag, want %v", saved, want)
	}
}

// drag presses at column from, moves to column to and releases there.
func drag(a *App, from, to int) {
	a.Update(tea.MouseClickMsg{X: from, Y: 5, Button: tea.MouseLeft})
	a.Update(tea.MouseMotionMsg{X: to, Y: 5, Button: tea.MouseLeft})
	a.Update(tea.MouseReleaseMsg{X: to, Y: 5, Button: tea.MouseLeft})
	_ = a.View()
}

// borderColumns returns the columns row 5 of the screen draws a vertical
// pane border in.
func borderColumns(a *App) []int {
	row := []rune(strings.Split(ansi.Strip(a.View().Content), "\n")[5])
	var cols []int
	for x, r := range row {
		if r == '│' || r == '┃' {
			cols = append(cols, x)
		}
	}
	return cols
}

func newThreadResizeApp(t *testing.T, enabled bool) *App {
	t.Helper()
	a := newTestApp(t, withSize(200, 40),
		withChannels(sidebar.ChannelItem{ID: "C1", Name: "general", Type: "channel"}))
	a.SetSidebarStyle(SidebarStyle{MouseResize: enabled})
	a.threadVisible = true
	_ = a.View()
	return a
}

// TestPaneResize_GrabsTheDrawnBorders: both lines drawn at a boundary, and
// the gap between them, start the drag, and the boundary moves by as much
// as the pointer does.
func TestPaneResize_GrabsTheDrawnBorders(t *testing.T) {
	// Sidebar left/right, messages left/right, thread left/right.
	cols := borderColumns(newThreadResizeApp(t, true))
	if len(cols) != 6 {
		t.Fatalf("precondition: borders at %v, want 6", cols)
	}
	for x := cols[1]; x <= cols[2]; x++ {
		a := newThreadResizeApp(t, true)
		before := a.sidebar.Width()
		drag(a, x, x-5)
		if got := a.sidebar.Width(); got != before-5 {
			t.Errorf("sidebar grabbed at column %d: width %d, want %d", x, got, before-5)
		}
	}
	for x := cols[3]; x <= cols[4]; x++ {
		a := newThreadResizeApp(t, true)
		before := a.computeFrame()
		drag(a, x, x+7)
		after := a.computeFrame()
		if after.ThreadWidth != before.ThreadWidth-7 || after.MsgWidth != before.MsgWidth+7 {
			t.Errorf("thread grabbed at column %d: thread %d, messages %d, want %d, %d", x,
				after.ThreadWidth, after.MsgWidth, before.ThreadWidth-7, before.MsgWidth+7)
		}
	}
}

func TestPaneResize_CompactThreadBoundary(t *testing.T) {
	a := newThreadResizeApp(t, true)
	a.compact = true
	_ = a.View()
	before := a.computeFrame().ThreadWidth
	drag(a, a.layout.MsgEnd()-1, a.layout.MsgEnd()+9)
	if got := a.computeFrame().ThreadWidth; got != before-10 {
		t.Errorf("thread width %d, want %d", got, before-10)
	}
}

func TestThreadResize_SavesOnlyAChangedWidth(t *testing.T) {
	a := newThreadResizeApp(t, true)
	var saved []int
	wireThreadWidthSaver(a, func(w int) { saved = append(saved, w) })
	border := a.layout.MsgEnd()

	drag(a, border, border)
	if len(saved) != 0 || a.threadWidth != 0 {
		t.Fatalf("a plain click on the border saved %v and chose width %d", saved, a.threadWidth)
	}
	drag(a, border, border+7)
	if want := []int{a.computeFrame().ThreadWidth}; !slices.Equal(saved, want) {
		t.Errorf("saved %v after a drag, want %v", saved, want)
	}
}

// TestThreadResize_SavesTheDrawnWidth: a drag past a limit saves the width
// on screen, so dragging back later moves the border at once.
func TestThreadResize_SavesTheDrawnWidth(t *testing.T) {
	for _, to := range []int{0, 199} {
		a := newThreadResizeApp(t, true)
		var saved []int
		wireThreadWidthSaver(a, func(w int) { saved = append(saved, w) })
		drag(a, a.layout.MsgEnd(), to)
		if want := []int{a.computeFrame().ThreadWidth}; !slices.Equal(saved, want) {
			t.Errorf("drag to column %d saved %v, want the drawn %v", to, saved, want)
		}
	}
}

func TestPaneResize_IgnoredWhen(t *testing.T) {
	tests := []struct {
		name    string
		enabled bool
		setup   func(a *App)
	}{
		{"mouse_resize is off", false, func(*App) {}},
		{"the messages are full screen", true, func(a *App) { a.fullscreen, a.focusedPanel = true, PanelMessages }},
		{"the thread is full screen", true, func(a *App) { a.fullscreen, a.focusedPanel = true, PanelThread }},
		{"no thread is open", true, func(a *App) { a.threadVisible = false }},
		{"the panes are stacked", true, func(a *App) { a.width = 120 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newThreadResizeApp(t, tt.enabled)
			tt.setup(a)
			_ = a.View()
			sidebarW := a.sidebar.Width()
			for _, x := range []int{0, a.layout.MsgEnd() - 1, a.layout.MsgEnd()} {
				drag(a, x, x+7)
			}
			if a.threadWidth != 0 || a.sidebar.Width() != sidebarW {
				t.Errorf("thread width %d, sidebar %d, want 0, %d", a.threadWidth, a.sidebar.Width(), sidebarW)
			}
		})
	}
}

func TestThreadResize_Keys(t *testing.T) {
	a := newThreadResizeApp(t, false)
	var saved []int
	wireThreadWidthSaver(a, func(w int) { saved = append(saved, w) })
	before := a.computeFrame().ThreadWidth

	press(a, '}')
	if got := a.computeFrame().ThreadWidth; got != before+5 {
		t.Errorf("} made the thread %d wide, want %d", got, before+5)
	}
	press(a, '{')
	press(a, '{')
	if got := a.computeFrame().ThreadWidth; got != before-5 {
		t.Errorf("{ made the thread %d wide, want %d", got, before-5)
	}
	if want := []int{before + 5, before, before - 5}; !slices.Equal(saved, want) {
		t.Errorf("saved %v, want %v", saved, want)
	}
}

func TestThreadResize_KeysNeedBothPanes(t *testing.T) {
	a := newThreadResizeApp(t, false)
	var saved []int
	wireThreadWidthSaver(a, func(w int) { saved = append(saved, w) })
	a.fullscreen = true
	press(a, '}')
	a.fullscreen, a.threadVisible = false, false
	press(a, '{')
	if a.threadWidth != 0 || len(saved) != 0 {
		t.Errorf("width %d, saved %v with no boundary on screen", a.threadWidth, saved)
	}
}

// TestThreadResize_NeverStacks: a narrow thread beside the messages on a
// terminal too small for the automatic layout has no room to grow, and
// widening it must not make the panes stack.
func TestThreadResize_NeverStacks(t *testing.T) {
	a := newThreadResizeApp(t, false)
	a.width, a.threadWidth = 142, 60
	press(a, '}')
	if f := a.computeFrame(); f.ThreadWidth != 60 || f.MsgWidth != 40 {
		t.Errorf("thread %d, messages %d after }, want 60, 40", f.ThreadWidth, f.MsgWidth)
	}
}

// TestThreadWidth_FollowsTheWorkspace: each workspace has its own width,
// and one without a saved width goes back to automatic.
func TestThreadWidth_FollowsTheWorkspace(t *testing.T) {
	a := newTestApp(t, withSize(200, 40))
	a.Update(WorkspaceReadyMsg{TeamID: "T1", TeamName: "One", InitialActive: true, ThreadWidth: 60})
	if a.threadWidth != 60 {
		t.Fatalf("width at startup %d, want 60", a.threadWidth)
	}
	a.Update(WorkspaceSwitchedMsg{TeamID: "T2", TeamName: "Two"})
	if a.threadWidth != 0 {
		t.Errorf("width %d carried into a workspace that has none", a.threadWidth)
	}
	a.Update(WorkspaceSwitchedMsg{TeamID: "T1", TeamName: "One", ThreadWidth: 60})
	if a.threadWidth != 60 {
		t.Errorf("width %d after switching back, want 60", a.threadWidth)
	}
}

// TestThreadResize_BlockedKeepsTheChosenWidth: the terminal has no room for
// the chosen width, so the thread is drawn narrower. A resize that leaves
// the border where it was must not replace the choice with the drawn width.
func TestThreadResize_BlockedKeepsTheChosenWidth(t *testing.T) {
	tests := []struct {
		name   string
		resize func(a *App)
	}{
		{"} at the limit", func(a *App) { press(a, '}') }},
		{"a drag past the limit", func(a *App) { drag(a, a.layout.MsgEnd(), a.layout.MsgEnd()-20) }},
		{"a drag there and back", func(a *App) {
			border := a.layout.MsgEnd()
			a.Update(tea.MouseClickMsg{X: border, Y: 5, Button: tea.MouseLeft})
			a.Update(tea.MouseMotionMsg{X: border + 20, Y: 5, Button: tea.MouseLeft})
			a.Update(tea.MouseMotionMsg{X: border, Y: 5, Button: tea.MouseLeft})
			a.Update(tea.MouseReleaseMsg{X: border, Y: 5, Button: tea.MouseLeft})
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newThreadResizeApp(t, true)
			var saved []int
			wireThreadWidthSaver(a, func(w int) { saved = append(saved, w) })
			a.threadWidth = 150
			_ = a.View()
			if got := a.computeFrame().ThreadWidth; got >= 150 {
				t.Fatalf("precondition: thread drawn %d wide, want it capped", got)
			}
			tt.resize(a)
			if a.threadWidth != 150 || len(saved) != 0 {
				t.Errorf("chosen width %d, saved %v, want 150 and nothing saved", a.threadWidth, saved)
			}
		})
	}
}

// TestPaneResize_SavesForTheWorkspaceShown: the saves name the workspace on
// screen, since the active one changes before the UI shows a switch.
func TestPaneResize_SavesForTheWorkspaceShown(t *testing.T) {
	a := newThreadResizeApp(t, true)
	a.activeTeamID = "T1"
	var saved []string
	a.SetSettingsService(core.NewSettingsService(nil,
		func(teamID string, _ int) { saved = append(saved, "sidebar "+teamID) },
		func(teamID string, _ int) { saved = append(saved, "thread "+teamID) }))

	press(a, ']')
	press(a, '[')
	press(a, '{')
	_ = a.View()
	drag(a, a.layout.SidebarEnd()-1, a.layout.SidebarEnd()+4)
	drag(a, a.layout.MsgEnd(), a.layout.MsgEnd()+5)
	want := []string{"sidebar T1", "sidebar T1", "thread T1", "sidebar T1", "thread T1"}
	if !slices.Equal(saved, want) {
		t.Errorf("saved %v, want %v", saved, want)
	}
}

// TestPaneResize_SwitchEndsTheDrag: a workspace switch that arrives during
// a drag must not give the new workspace the old one's width.
func TestPaneResize_SwitchEndsTheDrag(t *testing.T) {
	a := newThreadResizeApp(t, true)
	var saved []int
	wireThreadWidthSaver(a, func(w int) { saved = append(saved, w) })
	border := a.layout.MsgEnd()
	a.Update(tea.MouseClickMsg{X: border, Y: 5, Button: tea.MouseLeft})
	a.Update(tea.MouseMotionMsg{X: border + 5, Y: 5, Button: tea.MouseLeft})
	a.Update(WorkspaceSwitchedMsg{TeamID: "T2", TeamName: "Two", ThreadWidth: 60})
	a.threadVisible = true
	_ = a.View()
	a.Update(tea.MouseMotionMsg{X: border + 9, Y: 5, Button: tea.MouseLeft})
	a.Update(tea.MouseReleaseMsg{X: border + 9, Y: 5, Button: tea.MouseLeft})
	if a.threadWidth != 60 || len(saved) != 0 {
		t.Errorf("width %d, saved %v after the switch, want 60 and nothing saved", a.threadWidth, saved)
	}
}

// TestThreadResize_FullscreenDuringADrag: going full screen before the
// release changes the drawn width, which nobody chose.
func TestThreadResize_FullscreenDuringADrag(t *testing.T) {
	for _, moved := range []int{0, 7} {
		a := newThreadResizeApp(t, true)
		a.focusedPanel = PanelThread
		var saved, want []int
		wireThreadWidthSaver(a, func(w int) { saved = append(saved, w) })
		border, before := a.layout.MsgEnd(), a.computeFrame().ThreadWidth
		if moved != 0 {
			want = []int{before - moved}
		}
		a.Update(tea.MouseClickMsg{X: border, Y: 5, Button: tea.MouseLeft})
		if moved != 0 {
			a.Update(tea.MouseMotionMsg{X: border + moved, Y: 5, Button: tea.MouseLeft})
		}
		press(a, 'f')
		if !a.fullscreen {
			t.Fatal("precondition: f did not go full screen")
		}
		_ = a.View()
		a.Update(tea.MouseReleaseMsg{X: border + moved, Y: 5, Button: tea.MouseLeft})
		if !slices.Equal(saved, want) {
			t.Errorf("moved %d columns: saved %v, want %v", moved, saved, want)
		}
	}
}
