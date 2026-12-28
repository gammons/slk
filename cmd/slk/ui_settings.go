package main

import (
	"time"

	"github.com/gammons/slk/internal/config"
	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ui"
	"github.com/gammons/slk/internal/ui/styles"
	versionpkg "github.com/gammons/slk/internal/version"
)

// uiSettings is the UI configuration (display and composer behaviour)
// run() and runDemo() both hand the App. It carries values rather than
// the config file so that demo mode can build one without loading any
// config.
type uiSettings struct {
	TimestampFormat  string
	DynamicTitle     bool
	MentionPills     bool
	TypingIndicators bool
	StaleAfter       time.Duration
	RightAlignBadges bool
	ChannelIndent    int
	SidebarStyle     ui.SidebarStyle
	MouseWheelLines  int
	ColoredUsernames bool
	Compact          bool
	ThreadAvatars    bool
	ThemeOverrides   core.Theme
	// Theme is [appearance] theme, the theme startup applies.
	Theme string
	// HideDeactivatedUsers is [general] hide_deactivated_users (default
	// on).
	HideDeactivatedUsers bool
	// StartCollapsed is [sidebar] start_collapsed.
	StartCollapsed bool
	// ShowUnreadInCollapsed is [sidebar] show_unread_in_collapsed.
	ShowUnreadInCollapsed bool
	// CatchUp is [sidebar] catch_up.
	CatchUp bool
	// StayInInsertAfterSend is [compose] stay_in_insert_after_send
	// (default off).
	StayInInsertAfterSend bool
	// ComposeVimMode is [compose] vim_mode (default off).
	ComposeVimMode bool
	// ReplyAvatars is [appearance] reply_avatars (default off).
	ReplyAvatars bool
	// WorkspacePickerVimKeys is [general] workspace_picker_vim_keys
	// (default off).
	WorkspacePickerVimKeys bool
	// EnterKeepsFocus is [sidebar] enter_keeps_focus (default off).
	EnterKeepsFocus bool
	// ClickOpensThread is [appearance] click_opens_thread (default on).
	ClickOpensThread bool
}

// sidebarStyleFromConfig is the [sidebar] look and behaviour switches.
func sidebarStyleFromConfig(s config.Sidebar) ui.SidebarStyle {
	return ui.SidebarStyle{
		Slack:            s.SlackStyle,
		PrivateGlyph:     s.PrivateGlyph,
		ActiveOnly:       s.ActiveOnly,
		MouseResize:      s.MouseResize,
		SortDMsByRecency: s.SortDMsByRecency,
		SortChannels:     s.SortChannels,
	}
}

// uiSettingsFromConfig is run()'s uiSettings, read from the loaded config.
func uiSettingsFromConfig(cfg config.Config) uiSettings {
	return uiSettings{
		TimestampFormat:        cfg.Appearance.TimestampFormat,
		DynamicTitle:           cfg.Appearance.DynamicTitle,
		MentionPills:           cfg.Sidebar.MentionPills,
		TypingIndicators:       cfg.Animations.TypingIndicators,
		StaleAfter:             time.Duration(cfg.Sidebar.HideInactiveAfterDays) * 24 * time.Hour,
		RightAlignBadges:       cfg.Sidebar.RightAlignBadges,
		ChannelIndent:          cfg.Sidebar.ChannelIndent,
		SidebarStyle:           sidebarStyleFromConfig(cfg.Sidebar),
		StartCollapsed:         cfg.Sidebar.StartCollapsed,
		ShowUnreadInCollapsed:  cfg.Sidebar.ShowUnreadInCollapsed,
		CatchUp:                cfg.Sidebar.CatchUp,
		MouseWheelLines:        cfg.Appearance.MouseWheelLines,
		ColoredUsernames:       cfg.Appearance.ColoredUsernames,
		Compact:                cfg.Appearance.Compact,
		ThreadAvatars:          cfg.Appearance.ThreadAvatars,
		ThemeOverrides:         cfg.Theme,
		Theme:                  cfg.Appearance.Theme,
		StayInInsertAfterSend:  cfg.Compose.StayInInsertAfterSend,
		ComposeVimMode:         cfg.Compose.VimMode,
		ReplyAvatars:           cfg.Appearance.ReplyAvatars,
		HideDeactivatedUsers:   cfg.General.HideDeactivatedUsers,
		WorkspacePickerVimKeys: cfg.General.WorkspacePickerVimKeys,
		EnterKeepsFocus:        cfg.Sidebar.EnterKeepsFocus,
		ClickOpensThread:       cfg.Appearance.ClickOpensThread,
	}
}

// applyUISettings installs s on app. The timestamp formatter feeds the
// optimistic instant-display path on send: the App mints a placeholder
// before the chat.postMessage round-trip and needs a Timestamp string
// that renders identically to messages arriving through the load path.
func applyUISettings(app *ui.App, s uiSettings) {
	app.SetHelpFooter(versionpkg.ModalFooter(version))
	app.SetBuildInfo(versionpkg.Short(version, commit))
	app.SetNowTimestampFormatter(func() string {
		return time.Now().Format(s.TimestampFormat)
	})
	app.SetDynamicTitle(s.DynamicTitle)
	app.SetTypingEnabled(s.TypingIndicators)
	app.SetRightAlignBadges(s.RightAlignBadges)
	app.SetChannelIndent(s.ChannelIndent)
	app.SetSidebarStyle(s.SidebarStyle)
	app.SetSidebarStaleThreshold(s.StaleAfter)
	app.SetMentionPills(s.MentionPills)
	app.SetHideDeactivatedUsers(s.HideDeactivatedUsers)
	app.SetSidebarStartCollapsed(s.StartCollapsed)
	app.SetSidebarShowUnreadInCollapsed(s.ShowUnreadInCollapsed)
	app.SetSidebarCatchUp(s.CatchUp)
	app.SetMouseWheelLines(s.MouseWheelLines)
	app.SetColoredUsernames(s.ColoredUsernames)
	app.SetCompact(s.Compact)
	app.SetThreadAvatars(s.ThreadAvatars)
	app.SetThemeItems(styles.ThemeNames())
	app.SetThemeOverrides(s.ThemeOverrides)
	app.SetThemeName(s.Theme)
	app.SetStayInInsertAfterSend(s.StayInInsertAfterSend)
	app.SetComposeVimMode(s.ComposeVimMode)
	app.SetReplyAvatars(s.ReplyAvatars)
	app.SetWorkspacePickerVimKeys(s.WorkspacePickerVimKeys)
	app.SetEnterKeepsFocus(s.EnterKeepsFocus)
	app.SetClickOpensThread(s.ClickOpensThread)
}
