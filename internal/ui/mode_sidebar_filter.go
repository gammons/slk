// internal/ui/mode_sidebar_filter.go
//
// Sidebar-filter mode key handler: `/` with the channel list focused
// (#410).
//
// Typing narrows the sidebar in place by name (sidebar.Model.SetFilter,
// case- and accent-insensitive). Every printable key types, j and k
// included; Up/Down and ctrl+p/ctrl+n move through the matches, as in
// the channel finder. Enter opens the highlighted conversation, Esc
// keeps the sidebar focused; both restore the full list, which SetMode
// does on any exit from the mode. The filter line is drawn at the
// bottom of the sidebar (renderSidebar).
package ui

import tea "charm.land/bubbletea/v2"

func (a *App) beginSidebarFilter() {
	a.sidebar.SetFilter("")
	a.statusbar.SetHelpHint("enter open · esc clear")
	a.SetMode(ModeSidebarFilter)
}

// endSidebarFilter is SetMode's exit hook for the mode.
func (a *App) endSidebarFilter() {
	a.sidebar.SetFilter("")
	a.statusbar.SetHelpHint(a.defaultHelpHint())
}

func handleSidebarFilterMode(a *App, msg tea.KeyMsg) tea.Cmd {
	switch s := normalizeFinderKey(msg); s {
	case "esc":
		a.SetMode(ModeNormal)
	case "enter":
		// Opens the highlighted conversation as the sidebar's Enter
		// does. SelectByID keeps the cursor on it once the full list is
		// back, even when its section is collapsed. With no conversation
		// highlighted (no matches, or a header) Enter only closes.
		item, ok := a.sidebar.SelectedItem()
		a.SetMode(ModeNormal)
		if !ok {
			return nil
		}
		a.sidebar.SelectByID(item.ID)
		keep := a.enterKeepsFocus
		return func() tea.Msg {
			return ChannelSelectedMsg{ID: item.ID, Name: item.Name, Type: item.Type, KeepFocus: keep}
		}
	case "up", "ctrl+p":
		a.sidebar.MoveUp()
	case "down", "ctrl+n":
		a.sidebar.MoveDown()
	case "backspace":
		if r := []rune(a.sidebar.Filter()); len(r) > 0 {
			a.sidebar.SetFilter(string(r[:len(r)-1]))
		}
	case "space":
		a.sidebar.SetFilter(a.sidebar.Filter() + " ")
	default:
		// Single runes only, as the `/` search prompt does.
		if len([]rune(s)) == 1 {
			a.sidebar.SetFilter(a.sidebar.Filter() + s)
		}
	}
	return nil
}
