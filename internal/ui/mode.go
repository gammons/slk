// internal/ui/mode.go
package ui

type Mode int

const (
	ModeNormal Mode = iota
	ModeInsert
	ModeCommand
	ModeSearch
	ModeChannelFinder
	ModeReactionPicker
	ModeWorkspaceFinder
	ModeThemeSwitcher
	ModePresenceMenu
	ModePresenceCustomSnooze
	ModeConfirm
	ModeHelp
	ModeNewMessage
	ModeReactionsView
	ModeLinkPicker
	ModeWorkspaceSearch
	ModeUserProfile
	ModeMarks
	ModeDrafts
	ModeSchedule
	ModeTodos
	ModeSuppressed
	ModeOpenSlackLink
	ModeAppView
	ModeStatusDialog
	ModeSidebarFilter
	// ModeComposeNormal is vi normal mode inside a composer
	// (compose.vim_mode): keys edit the draft instead of navigating.
	ModeComposeNormal
	modeCount // must stay last: the number of modes
)

// composing reports whether keys go to a composer: typed in insert
// mode, or as vi commands in compose-normal mode.
func (m Mode) composing() bool {
	return m == ModeInsert || m == ModeComposeNormal
}

// IsModalOverlay reports whether the mode is a full-screen modal
// overlay that captures input (channel finder, pickers, help,
// confirm, etc.), as opposed to the inline modes (normal, insert,
// command, search) where the main tab stays interactive.
//
// Used by the mouse-wheel router to decide whether a wheel notch
// scrolls the items inside the modal rather than the panel under
// the cursor on the main tab behind it.
func (m Mode) IsModalOverlay() bool {
	switch m {
	case ModeChannelFinder,
		ModeReactionPicker,
		ModeWorkspaceFinder,
		ModeThemeSwitcher,
		ModePresenceMenu,
		ModePresenceCustomSnooze,
		ModeConfirm,
		ModeHelp,
		ModeNewMessage,
		ModeReactionsView,
		ModeLinkPicker,
		ModeWorkspaceSearch,
		ModeUserProfile,
		ModeMarks,
		ModeDrafts,
		ModeSchedule,
		ModeTodos,
		ModeSuppressed,
		ModeOpenSlackLink,
		ModeAppView,
		ModeStatusDialog:
		return true
	default:
		return false
	}
}

func (m Mode) String() string {
	switch m {
	case ModeNormal:
		return "NORMAL"
	case ModeInsert:
		return "INSERT"
	case ModeCommand:
		return "COMMAND"
	case ModeSearch:
		return "SEARCH"
	case ModeChannelFinder:
		return "FIND"
	case ModeReactionPicker:
		return "REACT"
	case ModeWorkspaceFinder:
		return "WORKSPACE"
	case ModeThemeSwitcher:
		return "THEME"
	case ModePresenceMenu:
		return "STATUS"
	case ModePresenceCustomSnooze:
		return "STATUS-INPUT"
	case ModeConfirm:
		return "CONFIRM"
	case ModeHelp:
		return "HELP"
	case ModeNewMessage:
		return "NEW MSG"
	case ModeReactionsView:
		return "REACTIONS"
	case ModeLinkPicker:
		return "LINKS"
	case ModeWorkspaceSearch:
		return "WS-SEARCH"
	case ModeUserProfile:
		return "PROFILE"
	case ModeMarks:
		return "MARKS"
	case ModeDrafts:
		return "DRAFTS"
	case ModeSchedule:
		return "SCHEDULE"
	case ModeTodos:
		return "TO-DOS"
	case ModeSuppressed:
		return "HIDDEN"
	case ModeOpenSlackLink:
		return "OPEN LINK"
	case ModeAppView:
		return "APP VIEW"
	case ModeStatusDialog:
		return "SET STATUS"
	case ModeSidebarFilter:
		return "FILTER"
	case ModeComposeNormal:
		return "COMPOSE"
	default:
		return "UNKNOWN"
	}
}
