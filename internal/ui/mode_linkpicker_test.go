package ui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/messages/blockkit"
)

// Named mode_linkpicker_test.go, not mode_link_picker_test.go: the
// production file is internal/ui/mode_linkpicker.go and test files
// mirror their source file's name in this package.

// openLinkPicker drives the production `o` path
// (App.openLinksOfSelected) with a two-link message.
func openLinkPicker(t *testing.T, a *App) {
	a.focusedPanel = PanelMessages
	a.messagepane.SetMessages([]messages.MessageItem{{
		TS:   "1.0",
		Text: "<https://a.example/1|one> and <https://b.example/2|two>",
	}})
	if cmd := a.openLinksOfSelected(); cmd != nil {
		t.Fatalf("precondition: expected the modal path, got a cmd: %#v", cmd())
	}
	if !a.linkPicker.IsVisible() {
		t.Fatal("precondition: link picker did not open")
	}
	if got := len(a.linkPicker.Items()); got != 2 {
		t.Fatalf("precondition: %d picker items, want 2", got)
	}
	if a.pickerKind != "links" {
		t.Fatalf("precondition: pickerKind = %q, want %q", a.pickerKind, "links")
	}
}

// openFilePicker drives the production `d` path
// (App.downloadFilesOfSelected) with a two-attachment message. The
// picker is the same modal; only pickerKind differs.
func openFilePicker(t *testing.T, a *App) {
	a.focusedPanel = PanelMessages
	a.messagepane.SetMessages([]messages.MessageItem{{
		TS:          "1.0",
		Text:        "x",
		Attachments: []messages.Attachment{fileAtt("a.csv"), fileAtt("b.pdf")},
	}})
	if cmd := a.downloadFilesOfSelected(); cmd != nil {
		t.Fatalf("precondition: expected the modal path, got a cmd: %#v", cmd())
	}
	if !a.linkPicker.IsVisible() {
		t.Fatal("precondition: file picker did not open")
	}
	if a.pickerKind != "files" || len(a.pickerFiles) != 2 {
		t.Fatalf("precondition: pickerKind = %q with %d files, want \"files\" with 2",
			a.pickerKind, len(a.pickerFiles))
	}
}

// A forwarded message's links live in the shared attachment's text,
// not msg.Text -- the same gap the copy-message fix closed. `o` must
// find them there too instead of reporting no links.
func TestOpenLinksOfSelected_ForwardedMessage(t *testing.T) {
	a := NewApp()
	a.focusedPanel = PanelMessages
	a.messagepane.SetMessages([]messages.MessageItem{{
		TS: "1.0",
		LegacyAttachments: []blockkit.LegacyAttachment{
			{Text: "shared: <https://example.com/shared|check this out>"},
		},
	}})

	cmd := a.openLinksOfSelected()
	if cmd == nil {
		t.Fatal("cmd = nil, want OpenLinkMsg")
	}
	msg, ok := cmd().(OpenLinkMsg)
	if !ok {
		t.Fatalf("cmd() = %#v, want OpenLinkMsg", cmd())
	}
	if msg.URL != "https://example.com/shared" {
		t.Errorf("URL = %q, want %q", msg.URL, "https://example.com/shared")
	}
}

// TestLinkPickerModeKeys characterizes handleLinkPickerMode
// (mode_linkpicker.go:14). Unlike the other eight this one forwards
// msg.String() with no normalisation at all, relying on bubbletea's
// own "esc"/"enter"/"up"/"down" spellings.
func TestLinkPickerModeKeys(t *testing.T) {
	runKeyCases(t, ModeLinkPicker, []keyCase{
		{
			name:     "enter dispatches OpenLinkMsg for the highlighted link",
			setup:    openLinkPicker,
			key:      keyCode(tea.KeyEnter),
			wantMode: ModeNormal,
			assert: func(t *testing.T, a *App, cmd tea.Cmd) {
				if a.linkPicker.IsVisible() {
					t.Error("picker still visible after enter")
				}
				if cmd == nil {
					t.Fatal("cmd = nil, want an OpenLinkMsg cmd")
				}
				msg, ok := cmd().(OpenLinkMsg)
				if !ok {
					t.Fatalf("cmd() = %#v, want OpenLinkMsg", cmd())
				}
				if msg.URL != "https://a.example/1" {
					t.Errorf("URL = %q, want %q", msg.URL, "https://a.example/1")
				}
				// The links arm clears the picker state like the files
				// and esc arms do (#194).
				if a.pickerKind != "" || a.pickerFiles != nil {
					t.Errorf("pickerKind = %q, pickerFiles = %v; want both cleared", a.pickerKind, a.pickerFiles)
				}
			},
		},
		{
			name: "j then enter picks the second link",
			setup: func(t *testing.T, a *App) {
				openLinkPicker(t, a)
				_ = dispatchModeKey(a, keyPress('j'))
				if got := a.linkPicker.Selected(); got != 1 {
					t.Fatalf("precondition: selected = %d, want 1", got)
				}
			},
			key:      keyCode(tea.KeyEnter),
			wantMode: ModeNormal,
			assert: func(t *testing.T, a *App, cmd tea.Cmd) {
				if cmd == nil {
					t.Fatal("cmd = nil")
				}
				msg, ok := cmd().(OpenLinkMsg)
				if !ok {
					t.Fatalf("cmd() = %#v, want OpenLinkMsg", cmd())
				}
				if msg.URL != "https://b.example/2" {
					t.Errorf("URL = %q, want %q", msg.URL, "https://b.example/2")
				}
			},
		},
		{
			name:     "enter in files mode dispatches DownloadFileMsg and clears the picker state",
			setup:    openFilePicker,
			key:      keyCode(tea.KeyEnter),
			wantMode: ModeNormal,
			assert: func(t *testing.T, a *App, cmd tea.Cmd) {
				if cmd == nil {
					t.Fatal("cmd = nil, want a DownloadFileMsg cmd")
				}
				msg, ok := cmd().(DownloadFileMsg)
				if !ok {
					t.Fatalf("cmd() = %#v, want DownloadFileMsg", cmd())
				}
				if msg.Attachment.Name != "a.csv" {
					t.Errorf("attachment = %q, want %q", msg.Attachment.Name, "a.csv")
				}
				if a.pickerFiles != nil {
					t.Errorf("pickerFiles = %v, want nil", a.pickerFiles)
				}
				if a.pickerKind != "" {
					t.Errorf("pickerKind = %q, want empty", a.pickerKind)
				}
			},
		},
		{
			// The bounds guard exists because pickerFiles and the
			// picker's item list are two separate slices kept in sync
			// only by convention. Desynchronise them and the handler
			// drops the choice instead of panicking.
			name: "enter in files mode with a stale index drops the choice",
			setup: func(t *testing.T, a *App) {
				openFilePicker(t, a)
				a.pickerFiles = a.pickerFiles[:1]
				_ = dispatchModeKey(a, keyPress('j'))
				if got := a.linkPicker.Selected(); got != 1 {
					t.Fatalf("precondition: selected = %d, want 1 (out of range for 1 file)", got)
				}
			},
			key:      keyCode(tea.KeyEnter),
			wantMode: ModeNormal,
			assert: func(t *testing.T, a *App, cmd tea.Cmd) {
				if cmd != nil {
					t.Errorf("cmd = %#v, want nil for an out-of-range index", cmd())
				}
				if a.pickerFiles != nil {
					t.Errorf("pickerFiles = %v, want nil", a.pickerFiles)
				}
				if a.pickerKind != "" {
					t.Errorf("pickerKind = %q, want empty", a.pickerKind)
				}
			},
		},
		{
			name:     "esc closes the picker and clears the picker state",
			setup:    openFilePicker,
			key:      keyCode(tea.KeyEscape),
			wantMode: ModeNormal,
			assert: func(t *testing.T, a *App, cmd tea.Cmd) {
				if a.linkPicker.IsVisible() {
					t.Error("picker still visible after esc")
				}
				if a.pickerFiles != nil || a.pickerKind != "" {
					t.Errorf("pickerFiles = %v, pickerKind = %q, want both cleared", a.pickerFiles, a.pickerKind)
				}
				if cmd != nil {
					t.Errorf("cmd = %T, want nil", cmd)
				}
			},
		},
		{
			name:     "q closes the picker like esc",
			setup:    openLinkPicker,
			key:      keyPress('q'),
			wantMode: ModeNormal,
			assert: func(t *testing.T, a *App, _ tea.Cmd) {
				if a.linkPicker.IsVisible() {
					t.Error("picker still visible after q")
				}
				if a.pickerKind != "" {
					t.Errorf("pickerKind = %q, want empty", a.pickerKind)
				}
			},
		},
		{
			name:     "j moves the selection down",
			setup:    openLinkPicker,
			key:      keyPress('j'),
			wantMode: ModeLinkPicker,
			assert: func(t *testing.T, a *App, cmd tea.Cmd) {
				if got := a.linkPicker.Selected(); got != 1 {
					t.Errorf("selected = %d, want 1", got)
				}
				if cmd != nil {
					t.Errorf("cmd = %T, want nil", cmd)
				}
			},
		},
		{
			name:     "down moves the selection like j",
			setup:    openLinkPicker,
			key:      keyCode(tea.KeyDown),
			wantMode: ModeLinkPicker,
			assert: func(t *testing.T, a *App, _ tea.Cmd) {
				if got := a.linkPicker.Selected(); got != 1 {
					t.Errorf("selected = %d, want 1", got)
				}
			},
		},
		{
			// The control for the seven "shift+down navigates" rows in
			// the sibling tables. Those handlers open with a
			// `switch msg.Key().Code` that rewrites shift+down back to
			// "down"; this handler has no such switch, so the raw
			// Key.String() reaches linkpicker.HandleKey. Key.String()
			// prefixes active modifiers before the special-key name
			// (ultraviolet key.go:413-431, 459), so what arrives is
			// "shift+down", which matches nothing and is dropped.
			//
			// Same keystroke, opposite outcome, and the only
			// difference is the normalisation switch — which is what
			// makes those seven rows evidence rather than coincidence.
			name:     "shift+down is dropped: this handler does not normalise",
			setup:    openLinkPicker,
			key:      keyMod(tea.KeyDown, tea.ModShift),
			wantMode: ModeLinkPicker,
			assert: func(t *testing.T, a *App, cmd tea.Cmd) {
				if got := a.linkPicker.Selected(); got != 0 {
					t.Errorf("selected = %d, want 0: \"shift+down\" reaches the model unnormalised and matches nothing", got)
				}
				if !a.linkPicker.IsVisible() {
					t.Error("shift+down should not close the picker")
				}
				if cmd != nil {
					t.Errorf("cmd = %T, want nil", cmd)
				}
			},
		},
		{
			name: "k moves the selection back",
			setup: func(t *testing.T, a *App) {
				openLinkPicker(t, a)
				_ = dispatchModeKey(a, keyPress('j'))
			},
			key:      keyPress('k'),
			wantMode: ModeLinkPicker,
			assert: func(t *testing.T, a *App, _ tea.Cmd) {
				if got := a.linkPicker.Selected(); got != 0 {
					t.Errorf("selected = %d, want 0", got)
				}
			},
		},
		{
			// The setup moves DOWN off the boundary and then back UP
			// with the same key under test, so this row separates
			// "clamped at the top" from "ignored entirely". Asserting
			// only Selected() == 0 after one up would pass against a
			// handler that did nothing, which the "unhandled key" row
			// already covers.
			name: "up at the top clamps rather than wrapping",
			setup: func(t *testing.T, a *App) {
				openLinkPicker(t, a)
				_ = dispatchModeKey(a, keyCode(tea.KeyDown))
				if got := a.linkPicker.Selected(); got != 1 {
					t.Fatalf("precondition: selected = %d, want 1 after down", got)
				}
				_ = dispatchModeKey(a, keyCode(tea.KeyUp))
				if got := a.linkPicker.Selected(); got != 0 {
					t.Fatalf("precondition: selected = %d, want 0: up did not move the selection back", got)
				}
			},
			key:      keyCode(tea.KeyUp),
			wantMode: ModeLinkPicker,
			assert: func(t *testing.T, a *App, _ tea.Cmd) {
				if got := a.linkPicker.Selected(); got != 0 {
					t.Errorf("selected = %d, want 0: a further up at the top must clamp, not wrap", got)
				}
			},
		},
		{
			// linkpicker.Open leaves an empty picker visible, so enter
			// returns chosen=false and the handler's IsVisible guard
			// keeps the modal up. Unreachable from the `o`/`d` paths,
			// which only open the modal for 2+ items.
			name: "enter with no items keeps the modal open",
			setup: func(t *testing.T, a *App) {
				a.pickerKind = "links"
				a.linkPicker.Open("Open link", nil)
				if !a.linkPicker.IsVisible() {
					t.Fatal("precondition: empty picker should still be visible")
				}
			},
			key:      keyCode(tea.KeyEnter),
			wantMode: ModeLinkPicker,
			assert: func(t *testing.T, a *App, cmd tea.Cmd) {
				if cmd != nil {
					t.Errorf("cmd = %#v, want nil", cmd())
				}
				if !a.linkPicker.IsVisible() {
					t.Error("picker closed on an empty enter")
				}
			},
		},
		{
			name:     "an unhandled key is swallowed",
			setup:    openLinkPicker,
			key:      keyPress('z'),
			wantMode: ModeLinkPicker,
			assert: func(t *testing.T, a *App, cmd tea.Cmd) {
				if !a.linkPicker.IsVisible() {
					t.Error("z should not close the picker")
				}
				if got := a.linkPicker.Selected(); got != 0 {
					t.Errorf("selected = %d, want 0", got)
				}
				if cmd != nil {
					t.Errorf("cmd = %T, want nil", cmd)
				}
			},
		},
		{
			name: "key with the picker closed falls through to Normal",
			setup: func(t *testing.T, a *App) {
				if a.linkPicker.IsVisible() {
					t.Fatal("precondition: picker should start hidden")
				}
			},
			key:      keyPress('x'),
			wantMode: ModeNormal,
		},
	})
}

// Paste while filtering lands in the query (and narrows the rows); outside
// the filter line it is dropped like in every other non-insert mode.
func TestLinkPickerPaste(t *testing.T) {
	a := newTestAppWithMessages(t)
	openLinkPicker(t, a)

	_, _ = a.Update(tea.PasteMsg{Content: "b.example"})
	if got := a.linkPicker.Query(); got != "" {
		t.Fatalf("paste while navigating: query = %q, want empty", got)
	}

	_ = dispatchModeKey(a, keyPress('/'))
	_, _ = a.Update(tea.PasteMsg{Content: "https://b.exa\nmple"})
	if got := a.linkPicker.Query(); got != "https://b.exa mple" {
		t.Fatalf("query = %q, want the pasted text with the newline flattened", got)
	}
	if a.mode != ModeLinkPicker {
		t.Fatalf("mode = %v, want ModeLinkPicker", a.mode)
	}
}

// A click outside the picker closes it in one click even while the
// filter is open (esc alone would only clear the filter).
func TestLinkPickerOutsideClickWhileFilteringCloses(t *testing.T) {
	a := newTestAppWithMessages(t)
	openLinkPicker(t, a)
	_ = dispatchModeKey(a, keyPress('/'))
	_ = dispatchModeKey(a, keyPress('b'))
	if !a.linkPicker.IsFiltering() {
		t.Fatal("precondition: picker not filtering")
	}

	a.actionQueue = []actionPromptRef{{channelID: "C1", ts: "1.000"}} // arrived while the picker was open

	cmd := reduceModalClick(a, tea.MouseClickMsg{X: 0, Y: 0, Button: tea.MouseLeft})

	if a.linkPicker.IsVisible() {
		t.Error("picker still visible after one outside click")
	}
	if a.mode != ModeNormal {
		t.Errorf("mode = %v, want ModeNormal", a.mode)
	}
	rechecked := false
	for _, msg := range drainSkippingTimers(cmd) {
		if _, ok := msg.(actionPromptRecheckMsg); ok {
			rechecked = true
		}
	}
	if !rechecked {
		t.Error("closing the picker by an outside click should recheck the waiting action dialog")
	}
}
