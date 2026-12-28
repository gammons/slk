// internal/ui/mode_insert.go
//
// Insert-mode key handler (Phase 5l).
//
// Insert mode routes keys to the thread compose when the thread panel
// is focused and visible, else to the channel compose. The exception
// is Esc during an edit: it goes to the compose hosting the edit
// (editing.Panel()), whatever has focus. It also owns:
//
//   - Any key with active upload -> "Upload in progress" toast (no
//     draft mutations or sends while an upload is in flight).
//   - Esc with active edit       -> close any open compose picker
//     first, else cancel the edit.
//   - Esc otherwise              -> close any open compose picker
//     first, else exit insert mode (closing the draft preview).
//   - With compose.vim_mode, Esc that would cancel the edit or leave
//     a non-empty composer goes to vi normal mode instead
//     (ModeComposeNormal, mode_compose_normal.go).
//   - App Ctrl hotkey with stay_in_insert_after_send on and an empty
//     composer -> exit insert mode and run it as in normal mode.
//   - Ctrl+V                     -> smartPaste (clipboard image /
//     file path / verbatim text).
//   - Ctrl+U / Ctrl+C            -> clear compose (text +
//     attachments + uploading flag); the draft preview stays.
//     Ctrl+C does not open the quit prompt while in insert mode.
//   - Ctrl+R                     -> show / hide the draft preview
//     above the active compose (works with a picker open).
//   - Ctrl+O (thread compose)    -> toggle "also send to channel" for
//     the next thread reply.
//   - Ctrl+E                     -> edit the draft in $VISUAL/$EDITOR
//     (suspends the TUI; see editor.go).
//   - Up / Down on first/last line -> jump to start/end of textarea.
//   - Plain Enter                -> send (or commit edit, or upload-
//     then-send if attachments present).
//   - Shift+Enter / Ctrl+J       -> insert literal newline.
//   - Other keys                 -> forward to compose; throttled
//     typing-indicator emit on every
//     text keystroke.
//
// Compose-overlay pickers (emoji / @mention / #channel / slash
// command) get priority on Up/Down/Enter: when a picker is active,
// those keys go to the picker so the user can navigate / select.
// Enter completes a slash command instead of running it.
package ui

import (
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ui/compose"
)

// applyPickerKey gives the open popup msg. handled is false only when
// Enter closed the slash picker without changing the text: nothing
// matched, so the popup was not even drawn, and the send path should
// run the command or post the text. Every other key stays with the popup.
func applyPickerKey(c *compose.Model, msg tea.KeyMsg, isSend bool) (tea.Cmd, bool) {
	wasCommand := c.IsCommandActive()
	before := c.Value()
	updated, cmd := c.Update(msg)
	*c = updated
	if wasCommand && isSend && !c.IsCommandActive() && c.Value() == before {
		return nil, false
	}
	return cmd, true
}

func handleInsertMode(a *App, msg tea.KeyMsg) tea.Cmd {
	if a.compose.Uploading() || a.threadCompose.Uploading() {
		// An upload is in flight: no insert-mode key may mutate the
		// in-flight caption or send through the other composer. A
		// single early return covers every key (Esc included),
		// replacing the former Esc-only guard.
		return toastWithClear(a, "Upload in progress", 2*time.Second)
	}
	if a.editing.IsActive() && key.Matches(msg, a.keys.Escape) {
		// If a picker is active in the relevant compose, close it
		// instead of cancelling the edit.
		target := &a.compose
		if a.editing.Panel() == PanelThread {
			target = &a.threadCompose
		}
		if target.PickerActive() {
			target.DismissPicker()
			return nil
		}
		if a.composeVim {
			a.enterComposeNormal()
			return nil
		}
		a.cancelEdit()
		return nil
	}
	if a.stayInInsertAfterSend && a.insertComposerEmpty() && a.isAppHotkey(msg) {
		// Every app Ctrl shortcut doubles as a textarea editing key
		// (ctrl+p previous line, ctrl+a line start, ...). With
		// stay_in_insert_after_send on, insert mode is where a send
		// leaves you, so with nothing in the composer the shortcut
		// means what it means in normal mode. Leaving insert mode
		// this way rechecks waiting dialogs, as Esc does, sequenced
		// after the shortcut's command so a modal or view that
		// command opens (ctrl+n's picker comes from the message it
		// returns) is in place first; a dialog under a modal waits
		// for it to close.
		a.exitInsert()
		cmd := handleNormalMode(a, msg)
		if cmd == nil {
			return a.tryOpenActionPrompt()
		}
		return tea.Sequence(cmd, func() tea.Msg { return actionPromptRecheckMsg{} })
	}
	if key.Matches(msg, a.keys.Escape) {
		// If a picker is active, close it instead of exiting insert mode.
		target := &a.compose
		if a.focusedPanel == PanelThread && a.threadVisible {
			target = &a.threadCompose
		}
		if target.PickerActive() {
			target.DismissPicker()
			return nil
		}
		if a.composeVim && a.activeComposer().Value() != "" {
			a.enterComposeNormal()
			return nil
		}
		a.exitInsert()
		return a.tryOpenActionPrompt()
	}

	code := msg.Key().Code
	// Lock-state bits (NumLock/CapsLock) ride along in Mod on terminals
	// implementing the Kitty Keyboard Protocol, regardless of whether
	// they're relevant to the binding — strip them before comparing.
	mod := msg.Key().Mod &^ (tea.ModCapsLock | tea.ModNumLock | tea.ModScrollLock)
	isPaste := code == 'v' && mod == tea.ModCtrl
	if isPaste {
		return a.smartPaste()
	}
	if code == 'e' && mod == tea.ModCtrl {
		return a.openComposeInEditor()
	}

	// Insert-mode shortcuts that operate on the active compose:
	//   Ctrl+U / Ctrl+C -> clear compose (text + attachments + uploading flag)
	//   Up      -> if cursor on first line, jump to start of textarea
	//   Down    -> if cursor on last line,  jump to end of textarea
	target := &a.compose
	if a.focusedPanel == PanelThread && a.threadVisible {
		target = &a.threadCompose
	}
	if key.Matches(msg, a.keys.DraftPreview) {
		target.TogglePreview()
		return nil
	}
	if (code == 'u' || code == 'c') && mod == tea.ModCtrl {
		// Clearing the box is not a send: the draft preview stays.
		preview := target.PreviewOn()
		target.Reset()
		target.SetPreview(preview)
		return nil
	}
	// If a compose-overlay picker (emoji / @mention / #channel /
	// slash command) is active, let it own Up/Down so users can
	// navigate the suggestion list. Without this guard, the
	// jump-to-start/end shortcuts below swallow the arrow keys
	// before the picker ever sees them.
	pickerActive := target.PickerActive()
	// Ctrl+O toggles Slack's "Also send to #channel" for the next
	// thread reply. Thread compose only -- the channel compose has no
	// broadcast concept. Skipped while a picker is active so picker
	// navigation keys keep precedence.
	if target == &a.threadCompose && !pickerActive && code == 'o' && mod == tea.ModCtrl {
		a.threadCompose.ToggleBroadcast()
		return nil
	}
	if !pickerActive {
		if code == tea.KeyUp && mod == 0 && target.CursorAtFirstLine() {
			target.MoveCursorToStart()
			return nil
		}
		if code == tea.KeyDown && mod == 0 && target.CursorAtLastLine() {
			target.MoveCursorToEnd()
			return nil
		}
	}
	// Plain Enter sends; Shift+Enter (and Ctrl+J as a fallback
	// for terminals that don't disambiguate modifiers) inserts a
	// newline. Alt+Enter sends with broadcast in thread compose
	// (one-shot send-with-broadcast without needing the Ctrl+O toggle).
	isAltEnter := code == tea.KeyEnter && mod.Contains(tea.ModAlt)
	isSend := code == tea.KeyEnter && !mod.Contains(tea.ModShift)
	isNewline := (code == tea.KeyEnter && mod.Contains(tea.ModShift)) ||
		(code == 'j' && mod == tea.ModCtrl)

	// Determine which compose box is active based on focused panel.
	if a.focusedPanel == PanelThread && a.threadVisible {
		// If a picker is active, forward all keys to compose
		// (including Enter).
		if a.threadCompose.PickerActive() {
			if cmd, handled := applyPickerKey(&a.threadCompose, msg, isSend); handled {
				return cmd
			}
		}

		// Thread reply compose.
		if isNewline {
			var cmd tea.Cmd
			a.threadCompose, cmd = a.threadCompose.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			return cmd
		}
		if isSend {
			draftKey := core.DraftKey{TeamID: a.activeTeamID, ChannelID: a.threadPanel.ChannelID(), ThreadTS: a.threadPanel.ThreadTS()}
			if a.drafts.scheduling[draftKey] {
				return toastWithClear(a, schedulePending, 3*time.Second)
			}
			// A channel that takes no messages takes no thread replies
			// either.
			if !a.editing.IsActive() {
				if r := a.sendBlockedReason(draftKey.ChannelID); r != "" {
					return toastWithClear(a, r, 2*time.Second)
				}
			}
			if cmd, ok := a.trySlashCommand(PanelThread, &a.threadCompose, draftKey.ChannelID, draftKey.ThreadTS); ok {
				return cmd
			}
			if a.threadCompose.HasAttachments() {
				cmd := a.submitWithAttachments(&a.threadCompose)
				if a.threadCompose.Uploading() {
					// An upload keeps the composer busy until its
					// result lands, so leave insert mode whatever
					// stay_in_insert_after_send says.
					a.exitInsert()
				}
				return cmd
			}
			if a.editing.IsActive() && a.editing.Panel() == PanelThread {
				return a.submitEdit(a.threadCompose.Value(), a.threadCompose.TranslateMentionsForSend(a.threadCompose.Value()))
			}
			text := a.threadCompose.Value()
			if text != "" {
				text = a.threadCompose.TranslateMentionsForSend(text)
				broadcast := a.threadCompose.Broadcast() || isAltEnter
				a.threadCompose.Reset()
				a.noteDraftSent(draftKey)
				a.exitInsertAfterSend()
				send := func() tea.Msg {
					return SendThreadReplyMsg{
						ChannelID: draftKey.ChannelID,
						ThreadTS:  draftKey.ThreadTS,
						Text:      text,
						Broadcast: broadcast,
					}
				}
				return tea.Batch(send, a.tryOpenActionPrompt())
			}
			return nil
		}
		var cmd tea.Cmd
		a.threadCompose, cmd = a.threadCompose.Update(msg)
		a.typingOut.MaybeSend(a.threadPanel.ChannelID())
		return cmd
	}

	// Channel message compose.
	// If a picker is active, forward all keys to compose
	// (including Enter).
	if a.compose.PickerActive() {
		if cmd, handled := applyPickerKey(&a.compose, msg, isSend); handled {
			return cmd
		}
	}

	if isNewline {
		var cmd tea.Cmd
		a.compose, cmd = a.compose.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		return cmd
	}
	if isSend {
		draftKey := core.DraftKey{TeamID: a.activeTeamID, ChannelID: a.activeChannelID}
		if a.drafts.scheduling[draftKey] {
			return toastWithClear(a, schedulePending, 3*time.Second)
		}
		// Backstop: the channel cannot receive messages (the probe may
		// land after insert mode was entered by a path other than `i`).
		if a.composeDisabled && !a.editing.IsActive() {
			return toastWithClear(a, a.composeBlockedText(), 2*time.Second)
		}
		if cmd, ok := a.trySlashCommand(PanelMessages, &a.compose, draftKey.ChannelID, ""); ok {
			return cmd
		}
		if a.compose.HasAttachments() {
			cmd := a.submitWithAttachments(&a.compose)
			if a.compose.Uploading() {
				// Same as the thread branch: an in-flight upload
				// leaves insert mode regardless of the option.
				a.exitInsert()
			}
			return cmd
		}
		if a.editing.IsActive() && a.editing.Panel() == PanelMessages {
			return a.submitEdit(a.compose.Value(), a.compose.TranslateMentionsForSend(a.compose.Value()))
		}
		text := a.compose.Value()
		if text != "" {
			text = a.compose.TranslateMentionsForSend(text)
			// The draft key holds the target before the deferred send runs.
			a.compose.Reset()
			a.noteDraftSent(draftKey)
			a.exitInsertAfterSend()
			send := func() tea.Msg {
				return SendMessageMsg{
					ChannelID: draftKey.ChannelID,
					Text:      text,
				}
			}
			return tea.Batch(send, a.tryOpenActionPrompt())
		}
		return nil
	}

	var cmd tea.Cmd
	a.compose, cmd = a.compose.Update(msg)
	a.typingOut.MaybeSend(a.activeChannelID)
	return cmd
}

// insertComposerEmpty reports whether the composer insert mode is typing
// into holds nothing: no text, no attachments, and no edit in progress.
// The thread composer is the target when the thread pane is focused and
// visible, matching the Esc handling above.
func (a *App) insertComposerEmpty() bool {
	if a.editing.IsActive() {
		return false
	}
	c := &a.compose
	if a.focusedPanel == PanelThread && a.threadVisible {
		c = &a.threadCompose
	}
	return c.Value() == "" && !c.HasAttachments()
}

// isAppHotkey reports whether msg is one of the app's Ctrl shortcuts that
// insert mode hands to the normal-mode handler when the composer is empty
// (see insertComposerEmpty). Keys people repeat to delete text stay out,
// so one press too many cannot change mode: Ctrl+W (delete word, the
// window prefix), Ctrl+H (backspace, back) and Ctrl+K (delete to line
// end, forward), and with Ctrl+K its forward twin Ctrl+L. So do Ctrl+E
// (external editor) and Ctrl+O (broadcast), which are composer keys, and
// Ctrl+U / Ctrl+D, which scroll a pane and would leave insert mode for
// no gain. The rest work again after Esc.
func (a *App) isAppHotkey(msg tea.KeyMsg) bool {
	return key.Matches(msg,
		a.keys.FuzzyFinder, a.keys.FuzzyFinderAlt,
		a.keys.NewMessage, a.keys.ActivityView,
		a.keys.WorkspaceSearch, a.keys.PresenceMenu,
		a.keys.ToggleSidebar, a.keys.ToggleWorkspaceRail, a.keys.ToggleThread,
		a.keys.ThemeSwitcher, a.keys.ThemeSwitcherGlobal,
	)
}
