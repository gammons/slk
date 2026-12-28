package ui

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"

	"github.com/gammons/slk/internal/ui/workspace"
)

// computeWindowTitle builds the slk terminal-window-title string from
// pre-computed inputs. Pure (no I/O, no App reference); table-driven
// tests in app_title_test.go cover the full output matrix.
//
// The caller (App.notifyReadStateChanged) sources each input from the
// collaborator that already owns it:
//
//   - activeTeamID:   App.activeTeamID
//   - workspaceName:  App.workspaceRail.NameByID(activeTeamID)
//   - activeUnreads:  App.sidebar.UnreadChannelCount() (mute-filtered)
//   - otherUnreads:   App.workspaceRail.OtherUnreadCount(activeTeamID)
//
// Pre-bootstrap, activeTeamID is "" and the function returns a bare
// "slk" regardless of any stray non-zero counts. See
// docs/superpowers/specs/2026-05-21-tab-title-unread-indicator-design.md.
func computeWindowTitle(activeTeamID, workspaceName string, activeUnreads, otherUnreads int) string {
	if activeTeamID == "" {
		return "slk"
	}
	return formatTitle(workspace.WorkspaceInitials(workspaceName), activeUnreads, otherUnreads)
}

// formatTitle assembles the final title string from already-derived
// pieces. Separated from computeWindowTitle so the assembly format is
// testable independent of input sourcing.
func formatTitle(initials string, active, other int) string {
	out := "slk " + initials
	if active > 0 {
		out += fmt.Sprintf(" (%d)", active)
	}
	if other > 0 {
		out += fmt.Sprintf(" +%d", other)
	}
	return out
}

// SetDynamicTitle controls whether the terminal title shows conversation names.
func (a *App) SetDynamicTitle(enabled bool) {
	a.dynamicTitle = enabled
}

// conversationWindowTitle uses the rendered frame: a hidden split or a
// workspace-wide list must not leak the previous conversation's label.
// The unread reporter continues to use the workspace-only title.
func (a *App) conversationWindowTitle(frame panelLayoutFrame) string {
	if !a.dynamicTitle || a.preview.Active() {
		return a.windowTitle
	}

	var channelID, name, kind, prefix string
	if a.focusedPanel == PanelThread && a.threadVisible && frame.ThreadWidth > 0 {
		channelID = a.threadPanel.ChannelID()
		if channelID == "" {
			return a.windowTitle
		}
		name, kind = a.threadPanel.Breadcrumb()
		prefix = "↳ "
	} else {
		if frame.MsgWidth <= 0 || (a.view != ViewChannels && a.view != ViewAppHome) {
			return a.windowTitle
		}
		if r := a.layout.focusedWinRect; a.wins.Len() > 1 && (r.W <= 0 || r.H <= 0) {
			return a.windowTitle
		}
		ch, ok := a.wins.Channel(a.focusedWin)
		if !ok {
			return a.windowTitle
		}
		channelID, name, kind = ch.ID, ch.Name, ch.Type
	}
	// DMNameResolvedMsg updates the workspace's names, not the snapshots
	// saved when the conversation or thread was opened.
	if resolved := a.channelNames[channelID]; resolved != "" {
		name = resolved
	}

	// Names come from Slack. Never let them terminate OSC 2, forge a
	// sixel frame marker, or reorder the rest of the title.
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, ansi.Strip(strings.ToValidUTF8(name, ""))))
	if name == "" {
		return a.windowTitle
	}
	switch kind {
	case "channel", "private":
		name = "#" + strings.TrimPrefix(name, "#")
	case "dm":
		name = "@" + strings.TrimPrefix(name, "@")
	}
	return ansi.Truncate(prefix+name, 48, "…") + " · " + strings.TrimPrefix(a.windowTitle, "slk ")
}
