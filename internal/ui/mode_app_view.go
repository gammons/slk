// internal/ui/mode_app_view.go
//
// Key handler for a modal an app opened. The dialog scrolls like the
// messages pane, b raises its button chooser, and esc (or q) dismisses
// it locally.
package ui

import (
	tea "charm.land/bubbletea/v2"
)

func handleAppViewMode(a *App, msg tea.KeyMsg) tea.Cmd {
	if a.appView.Current() == nil {
		// The view is gone (a refresh found none): do not trap the keys.
		a.SetMode(ModeNormal)
		return nil
	}
	// While a field is edited, its keys come first: the dialog's
	// navigation keys (space, escape, tab) must not run instead. Enter
	// submits a single-line field or the whole form; a modified enter
	// (ctrl+enter) submits even while editing a multiline one.
	if a.appView.EditingInput() >= 0 {
		switch {
		case msg.String() == "esc":
			a.appView.StopEdit()
			return nil
		case msg.String() == "enter":
			if a.appView.TypeIntoEdit("enter") {
				return nil // a multiline field takes the newline
			}
			return a.submitAppViewCmd()
		case msg.Key().Code == tea.KeyEnter: // ctrl+enter and friends
			return a.submitAppViewCmd()
		case msg.String() == "tab":
			a.appView.NextInput()
			return nil
		case msg.String() == "shift+tab":
			a.appView.PrevInput()
			return nil
		case msg.String() == "left":
			a.appView.CursorLeft()
			return nil
		case msg.String() == "right":
			a.appView.CursorRight()
			return nil
		case msg.String() == "home", msg.String() == "ctrl+a":
			a.appView.CursorHome()
			return nil
		case msg.String() == "end", msg.String() == "ctrl+e":
			a.appView.CursorEnd()
			return nil
		case msg.String() == "delete":
			a.appView.DeleteAtCursor()
			return nil
		case msg.String() == "up":
			a.appView.CursorUp()
			return nil
		case msg.String() == "down":
			a.appView.CursorDown()
			return nil
		}
		if key := msg.String(); key != "" {
			if key == "space" {
				key = " " // bubbletea names the bare Space key "space"
			}
			a.appView.TypeIntoEdit(key)
		}
		return nil
	}
	switch msg.Key().Code {
	case tea.KeyEscape:
		a.closeAppView()
		return nil
	case tea.KeyUp:
		a.appView.ScrollUp(1)
		return nil
	case tea.KeyDown:
		a.appView.ScrollDown(1)
		return nil
	case tea.KeyPgUp:
		a.appView.ScrollUp(a.appView.PageSize())
		return nil
	case tea.KeyPgDown, tea.KeySpace:
		a.appView.ScrollDown(a.appView.PageSize())
		return nil
	case tea.KeyHome:
		a.appView.GoToTop()
		return nil
	case tea.KeyEnd:
		a.appView.GoToBottom()
		return nil
	case tea.KeyEnter:
		if v := a.appView.Current(); v != nil && v.SubmitLabel != "" {
			return a.submitAppViewCmd()
		}
		return nil
	}
	switch msg.String() {
	case "q":
		a.closeAppView()
	case "j":
		a.appView.ScrollDown(1)
	case "k":
		a.appView.ScrollUp(1)
	case "g":
		a.appView.GoToTop()
	case "G":
		a.appView.GoToBottom()
	case "b":
		if a.appViewSubmitting {
			// The submit's answer will replace the dialog; opening the
			// chooser now would leave its buttons pressing the old
			// actions.
			return nil
		}
		return a.openAppViewActions()
	case "i":
		if n := a.appView.InputCount(); n > 0 {
			a.appView.BeginEdit(0)
		}
	case "tab":
		a.appView.NextInput()
		return nil
	case "shift+tab":
		a.appView.PrevInput()
		return nil
	}
	return nil
}
