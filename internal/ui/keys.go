// internal/ui/keys.go
package ui

import "charm.land/bubbles/v2/key"

type KeyMap struct {
	Up                  key.Binding
	Down                key.Binding
	Left                key.Binding
	Right               key.Binding
	Enter               key.Binding
	Escape              key.Binding
	InsertMode          key.Binding
	CommandMode         key.Binding
	SearchMode          key.Binding
	SearchNext          key.Binding
	SearchPrev          key.Binding
	WorkspaceSearch     key.Binding
	Tab                 key.Binding
	ShiftTab            key.Binding
	ToggleSidebar       key.Binding
	ToggleWorkspaceRail key.Binding
	SidebarGrow         key.Binding
	SidebarShrink       key.Binding
	ThreadGrow          key.Binding
	ThreadShrink        key.Binding
	ToggleThread        key.Binding
	ToggleFullscreen    key.Binding
	FuzzyFinder         key.Binding
	FuzzyFinderAlt      key.Binding
	Top                 key.Binding
	Bottom              key.Binding
	PageUp              key.Binding
	PageDown            key.Binding
	HalfPageUp          key.Binding
	HalfPageDown        key.Binding
	Quit                key.Binding
	QuitConfirm         key.Binding
	CloseThreadView     key.Binding
	Quote               key.Binding
	Reaction            key.Binding
	ReactionNav         key.Binding
	Edit                key.Binding
	Delete              key.Binding
	RemovePreview       key.Binding
	CopyMessage         key.Binding
	CopyPermalink       key.Binding
	OpenInBrowser       key.Binding
	ForwardMessage      key.Binding
	OpenPreview         key.Binding
	LoadImages          key.Binding
	OpenLink            key.Binding
	OpenSlackLink       key.Binding
	DownloadFile        key.Binding
	MarkUnread          key.Binding
	MarkSet             key.Binding
	JumpMark            key.Binding
	JumpToParent        key.Binding
	MarkBackJump        key.Binding
	MarksList           key.Binding
	MarksDelete         key.Binding
	DraftsList          key.Binding
	ScheduleDraft       key.Binding
	TodoAdd             key.Binding
	UnfollowThread      key.Binding
	FollowThread        key.Binding
	TodosList           key.Binding
	NextUnread          key.Binding
	PrevUnread          key.Binding
	NextMention         key.Binding
	PrevMention         key.Binding
	ActivityView        key.Binding
	ActivityUnread      key.Binding
	ActivityClear       key.Binding
	AppHome             key.Binding
	WorkspaceFinder     key.Binding
	NewMessage          key.Binding
	ThemeSwitcher       key.Binding
	ThemeSwitcherGlobal key.Binding
	ThemeNext           key.Binding
	ThemePrev           key.Binding // alt+Y: tmux extended-keys; alt+shift+Y: xterm modifyOtherKeys
	Compact             key.Binding
	PresenceMenu        key.Binding
	ToggleSection       key.Binding
	NavBack             key.Binding
	NavForward          key.Binding
	Help                key.Binding
	HelpCommand         key.Binding
	Version             key.Binding
	SaveThread          key.Binding
	RespondButtons      key.Binding
	ListReactions       key.Binding
	UserProfile         key.Binding
	Huddle              key.Binding
	Suppress            key.Binding
	Suppressed          key.Binding
	WindowPrefix        key.Binding
	WinSplit            key.Binding
	WinVSplit           key.Binding
	WinNavigate         key.Binding
	WinCycle            key.Binding
	WinClose            key.Binding
	WinOnly             key.Binding
	ToggleBroadcast     key.Binding
	OpenInEditor        key.Binding
	DraftPreview        key.Binding
}

func DefaultKeyMap() KeyMap {
	return KeyMap{
		Up:              key.NewBinding(key.WithKeys("k", "up"), key.WithHelp("k/up", "up")),
		Down:            key.NewBinding(key.WithKeys("j", "down"), key.WithHelp("j/down", "down")),
		Left:            key.NewBinding(key.WithKeys("h", "left"), key.WithHelp("h/left", "left")),
		Right:           key.NewBinding(key.WithKeys("l", "right"), key.WithHelp("l/right", "right")),
		Enter:           key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "open/confirm")),
		Escape:          key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back")),
		InsertMode:      key.NewBinding(key.WithKeys("i"), key.WithHelp("i", "insert mode")),
		CommandMode:     key.NewBinding(key.WithKeys(":"), key.WithHelp(":", "command mode")),
		SearchMode:      key.NewBinding(key.WithKeys("/"), key.WithHelp("/", "search channel (filter list in sidebar)")),
		SearchNext:      key.NewBinding(key.WithKeys("n"), key.WithHelp("n", "next match")),
		SearchPrev:      key.NewBinding(key.WithKeys("N"), key.WithHelp("N", "prev match")),
		WorkspaceSearch: key.NewBinding(key.WithKeys("ctrl+f", "ctrl+/", "ctrl+_"), key.WithHelp("ctrl+f / ctrl+/ / :search", "search workspace messages")),
		Tab:             key.NewBinding(key.WithKeys("tab"), key.WithHelp("tab", "next panel")),
		ShiftTab:        key.NewBinding(key.WithKeys("shift+tab"), key.WithHelp("shift+tab", "prev panel")),
		ToggleSidebar:   key.NewBinding(key.WithKeys("ctrl+b"), key.WithHelp("ctrl+b", "toggle sidebar")),
		SidebarGrow:     key.NewBinding(key.WithKeys("]"), key.WithHelp("]", "widen sidebar")),
		SidebarShrink:   key.NewBinding(key.WithKeys("["), key.WithHelp("[", "narrow sidebar")),
		ThreadGrow:      key.NewBinding(key.WithKeys("}"), key.WithHelp("}", "widen thread")),
		ThreadShrink:    key.NewBinding(key.WithKeys("{"), key.WithHelp("{", "narrow thread")),
		ToggleThread:    key.NewBinding(key.WithKeys("ctrl+]"), key.WithHelp("ctrl+]", "toggle thread")),
		FuzzyFinder:     key.NewBinding(key.WithKeys("ctrl+t"), key.WithHelp("ctrl+t", "switch channel")),
		FuzzyFinderAlt:  key.NewBinding(key.WithKeys("ctrl+p"), key.WithHelp("ctrl+p", "switch channel")),
		Top:             key.NewBinding(key.WithKeys("g"), key.WithHelp("gg", "top")),
		Bottom:          key.NewBinding(key.WithKeys("G"), key.WithHelp("G", "bottom")),
		PageUp:          key.NewBinding(key.WithKeys("pgup"), key.WithHelp("PgUp", "page up")),
		PageDown:        key.NewBinding(key.WithKeys("pgdown"), key.WithHelp("PgDn", "page down")),
		HalfPageUp:      key.NewBinding(key.WithKeys("ctrl+u"), key.WithHelp("ctrl+u", "half page up")),
		HalfPageDown:    key.NewBinding(key.WithKeys("ctrl+d"), key.WithHelp("ctrl+d", "half page down")),
		Quit:            key.NewBinding(key.WithKeys("ctrl+c"), key.WithHelp("ctrl+c", "quit (confirm)")),
		QuitConfirm:     key.NewBinding(key.WithKeys("Q"), key.WithHelp("Q", "quit (confirm)")),
		Quote:           key.NewBinding(key.WithKeys(">"), key.WithHelp(">", "quote message")),
		CloseThreadView: key.NewBinding(key.WithKeys("q"), key.WithHelp("q", "close thread view")),
		Reaction:        key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "add reaction")),
		ReactionNav:     key.NewBinding(key.WithKeys("R"), key.WithHelp("R", "navigate reactions")),
		Edit:            key.NewBinding(key.WithKeys("E"), key.WithHelp("E", "edit message")),
		Delete:          key.NewBinding(key.WithKeys("D"), key.WithHelp("D", "delete message")),
		RemovePreview:   key.NewBinding(key.WithKeys("x"), key.WithHelp("x", "remove link preview")),
		CopyMessage:     key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "copy message")),
		CopyPermalink:   key.NewBinding(key.WithKeys("Y", "C"), key.WithHelp("Y/C", "copy permalink")),
		OpenInBrowser:   key.NewBinding(key.WithKeys("B"), key.WithHelp("B", "open message in browser")),
		ForwardMessage:  key.NewBinding(key.WithKeys("F"), key.WithHelp("F", "forward message")),
		OpenPreview:     key.NewBinding(key.WithKeys("O", "v"), key.WithHelp("O/v", "open image preview")),
		LoadImages:      key.NewBinding(key.WithKeys("I"), key.WithHelp("I", "load images the image_loading policy held back")),
		OpenLink:        key.NewBinding(key.WithKeys("o"), key.WithHelp("o", "open link in message")),
		OpenSlackLink:   key.NewBinding(key.WithKeys("P"), key.WithHelp("P", "open a pasted Slack message link")),
		DownloadFile:    key.NewBinding(key.WithKeys("d"), key.WithHelp("d", "download file in message")),
		MarkUnread:      key.NewBinding(key.WithKeys("U"), key.WithHelp("U", "mark unread")),
		MarkSet:         key.NewBinding(key.WithKeys("m"), key.WithHelp("m", "set mark (A-Z persist; sidebar: conversation)")),
		JumpMark:        key.NewBinding(key.WithKeys("'", "`"), key.WithHelp("'/`", "jump to mark")),
		JumpToParent:    key.NewBinding(key.WithKeys("p"), key.WithHelp("p", "go to the open thread's message in its channel")),
		// Keyless help-only entries (same trick as WorkspaceFinder
		// below). The back-jump is the doubled apostrophe consumed
		// inside the ' chord, and the two commands are dispatched from
		// the command registry, so none of them is a KeyMap binding —
		// but all three need to appear in the help overlay.
		MarkBackJump:   key.NewBinding(key.WithHelp("''", "back-jump to where you jumped from")),
		MarksList:      key.NewBinding(key.WithHelp(":marks", "list marks")),
		MarksDelete:    key.NewBinding(key.WithHelp(":delmarks", "delete marks by letter")),
		DraftsList:     key.NewBinding(key.WithHelp(":drafts", "list Slack drafts")),
		ScheduleDraft:  key.NewBinding(key.WithHelp(":schedule [RFC3339]", "send time picker")),
		TodoAdd:        key.NewBinding(key.WithHelp(":todo", "add selected message to Slack to-dos")),
		UnfollowThread: key.NewBinding(key.WithKeys("M"), key.WithHelp("M / :unfollow", "turn off notifications for thread")),
		FollowThread:   key.NewBinding(key.WithHelp(":follow", "turn on notifications for thread")),
		TodosList:      key.NewBinding(key.WithHelp(":todos", "open Slack to-dos")),
		NextUnread:     key.NewBinding(key.WithKeys("a"), key.WithHelp("a", "next unread channel")),
		PrevUnread:     key.NewBinding(key.WithKeys("A"), key.WithHelp("A", "prev unread channel")),
		NextMention:    key.NewBinding(key.WithKeys("z"), key.WithHelp("z", "next channel with mentions")),
		PrevMention:    key.NewBinding(key.WithKeys("Z"), key.WithHelp("Z", "prev channel with mentions")),
		ActivityView:   key.NewBinding(key.WithKeys("ctrl+a"), key.WithHelp("ctrl+a / :activity", "open activity")),
		ActivityUnread: key.NewBinding(key.WithKeys("u"), key.WithHelp("u", "Activity: toggle unread-only")),
		ActivityClear:  key.NewBinding(key.WithKeys("c"), key.WithHelp("c", "Activity: clear item")),
		AppHome:        key.NewBinding(key.WithKeys("t"), key.WithHelp("t", "app: home tab / messages")),
		// Keyless: ctrl+w is reserved as the window-command prefix
		// (window-management design §4). The keyless binding never
		// matches but keeps the help-overlay entry pointing at :ws
		// (1-9 also switch workspaces directly).
		WorkspaceFinder:     key.NewBinding(key.WithHelp(":ws", "switch workspace")),
		NewMessage:          key.NewBinding(key.WithKeys("ctrl+n"), key.WithHelp("ctrl+n", "new message")),
		ThemeSwitcher:       key.NewBinding(key.WithKeys("ctrl+y"), key.WithHelp("ctrl+y", "switch theme (per workspace)")),
		ThemeSwitcherGlobal: key.NewBinding(key.WithKeys("ctrl+shift+y"), key.WithHelp("ctrl+shift+y", "set default theme")),
		ThemeNext:           key.NewBinding(key.WithKeys("alt+y"), key.WithHelp("alt+y", "next theme (per workspace)")),
		ThemePrev:           key.NewBinding(key.WithKeys("alt+shift+y", "alt+Y", "alt+shift+Y"), key.WithHelp("alt+shift+y", "prev theme (per workspace)")),
		Compact:             key.NewBinding(key.WithHelp(":compact", "Toggle compact (IRC-like) style")),
		PresenceMenu:        key.NewBinding(key.WithKeys("ctrl+s"), key.WithHelp("ctrl+s", "set status")),
		ToggleWorkspaceRail: key.NewBinding(key.WithKeys("ctrl+g"), key.WithHelp("ctrl+g", "toggle workspace rail")),
		ToggleSection:       key.NewBinding(key.WithKeys("space"), key.WithHelp("space", "toggle section")),
		NavBack:             key.NewBinding(key.WithKeys("ctrl+h"), key.WithHelp("ctrl+h", "navigate back")),
		// ctrl+k was the original forward key. It stays bound for
		// existing users but is left out of the help overlay.
		NavForward: key.NewBinding(key.WithKeys("ctrl+l", "ctrl+k"), key.WithHelp("ctrl+l", "navigate forward")),
		Help:       key.NewBinding(key.WithKeys("?"), key.WithHelp("?", "show keybindings")),
		// Keyless, like MarksList: :help is dispatched from the
		// command registry. Kept apart from Help so the status-bar
		// hint, built from Help's key, stays "? for keybindings".
		HelpCommand:    key.NewBinding(key.WithHelp(":help", "show keybindings and : commands")),
		Version:        key.NewBinding(key.WithHelp(":version", "show the running build's version")),
		SaveThread:     key.NewBinding(key.WithKeys("S"), key.WithHelp("S", "save thread")),
		RespondButtons: key.NewBinding(key.WithKeys("b"), key.WithHelp("b", "respond to message buttons")),
		ListReactions:  key.NewBinding(key.WithKeys("L"), key.WithHelp("L", "list reactions")),
		UserProfile:    key.NewBinding(key.WithKeys("K"), key.WithHelp("K", "show profile / channel info")),
		Huddle:         key.NewBinding(key.WithKeys("H"), key.WithHelp("H / :huddle", "copy huddle link")),
		// Keyless, like MarksList: dispatched from the command registry.
		Suppress:   key.NewBinding(key.WithHelp(":suppress", "hide this author's messages")),
		Suppressed: key.NewBinding(key.WithHelp(":suppressed", "list hidden authors")),
		// Window commands (design §4). WindowPrefix is the only real
		// binding; the Win* entries are keyless help-only bindings
		// (same trick as WorkspaceFinder above) — actual dispatch of
		// the chord key happens in handleWindowChord.
		WindowPrefix: key.NewBinding(key.WithKeys("ctrl+w"), key.WithHelp("ctrl+w", "window commands")),
		WinSplit:     key.NewBinding(key.WithHelp("ctrl+w s / :sp", "split window")),
		WinVSplit:    key.NewBinding(key.WithHelp("ctrl+w v / :vsp", "vertical split window")),
		WinNavigate:  key.NewBinding(key.WithHelp("ctrl+w h/j/k/l", "focus window in direction")),
		WinCycle:     key.NewBinding(key.WithHelp("ctrl+w w", "cycle windows")),
		WinClose:     key.NewBinding(key.WithHelp("ctrl+w q / :q", "close window")),
		WinOnly:      key.NewBinding(key.WithHelp("ctrl+w o / :only", "close other windows")),
		// Insert mode, thread compose only: toggles Slack's
		// "Also send to #channel" checkbox for the next reply.
		// Alt+Enter sends and broadcasts in a single keystroke.
		ToggleBroadcast: key.NewBinding(key.WithKeys("ctrl+o"), key.WithHelp("ctrl+o / alt+enter", "also send reply to channel")),
		// Shadows the textarea's own ctrl+e (LineEnd); "End" still works.
		OpenInEditor: key.NewBinding(key.WithKeys("ctrl+e"), key.WithHelp("ctrl+e", "edit or show message in $EDITOR")),
		// Insert mode, either compose box: shows or hides the draft
		// preview above the box being typed in. Sending or leaving
		// insert mode closes it.
		DraftPreview: key.NewBinding(key.WithKeys("ctrl+r"), key.WithHelp("ctrl+r", "show / hide the draft preview")),
		// Normal mode: the focused pane (sidebar, channel or thread)
		// fills the terminal; f again returns to the panes.
		ToggleFullscreen: key.NewBinding(key.WithKeys("f"), key.WithHelp("f", "toggle fullscreen for focused pane")),
	}
}
