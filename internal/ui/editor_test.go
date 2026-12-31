package ui

import (
	"os"
	"os/exec"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ui/messages"
)

func TestResolveEditor_PrefersVisualOverEditorOverConfig(t *testing.T) {
	t.Setenv("VISUAL", "myvisual --flag")
	t.Setenv("EDITOR", "myeditor")

	parts, ok := ResolveEditor("configeditor")
	if !ok {
		t.Fatal("want ok=true")
	}
	want := []string{"myvisual", "--flag"}
	if len(parts) != len(want) || parts[0] != want[0] || parts[1] != want[1] {
		t.Fatalf("want VISUAL to win with %v, got %v", want, parts)
	}
}

func TestResolveEditor_EditorBeatsConfigWhenVisualUnset(t *testing.T) {
	t.Setenv("VISUAL", "")
	os.Unsetenv("VISUAL")
	t.Setenv("EDITOR", "nano")

	parts, ok := ResolveEditor("configeditor")
	if !ok || len(parts) != 1 || parts[0] != "nano" {
		t.Fatalf("want [nano] beating config, got %v ok=%v", parts, ok)
	}
}

func TestResolveEditor_FallsBackToConfigWhenNeitherEnvVarSet(t *testing.T) {
	os.Unsetenv("VISUAL")
	os.Unsetenv("EDITOR")

	parts, ok := ResolveEditor("myconfigeditor --wait")
	if !ok {
		t.Fatal("want ok=true from the config value")
	}
	want := []string{"myconfigeditor", "--wait"}
	if len(parts) != len(want) || parts[0] != want[0] || parts[1] != want[1] {
		t.Fatalf("want %v, got %v", want, parts)
	}
}

func TestResolveEditor_NoneConfiguredReturnsNotOk(t *testing.T) {
	os.Unsetenv("VISUAL")
	os.Unsetenv("EDITOR")

	if parts, ok := ResolveEditor(""); ok {
		t.Fatalf("want ok=false when nothing is configured, got %v", parts)
	}
}

func TestReduceEditorFinished_LoadsContentIntoChannelCompose(t *testing.T) {
	a := newTestAppWithMessages(t)
	a.setEditorForTest()
	f, err := os.CreateTemp(t.TempDir(), "slk-compose-*.md")
	if err != nil {
		t.Fatal(err)
	}
	path := f.Name()
	if _, err := f.WriteString("edited in vim\n\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()

	reduceComposeEditorFinished(a, ComposeEditorFinishedMsg{Panel: PanelMessages, Path: path})

	if got := a.compose.Value(); got != "edited in vim" {
		t.Fatalf("want channel compose %q, got %q", "edited in vim", got)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("want temp file removed, stat err = %v", err)
	}
}

func TestReduceEditorFinished_RoutesToThreadCompose(t *testing.T) {
	a := newTestAppWithMessages(t)
	a.setEditorForTest()
	f, err := os.CreateTemp(t.TempDir(), "slk-compose-*.md")
	if err != nil {
		t.Fatal(err)
	}
	path := f.Name()
	if _, err := f.WriteString("thread reply text"); err != nil {
		t.Fatal(err)
	}
	f.Close()

	reduceComposeEditorFinished(a, ComposeEditorFinishedMsg{Panel: PanelThread, Path: path})

	if got := a.threadCompose.Value(); got != "thread reply text" {
		t.Fatalf("want thread compose %q, got %q", "thread reply text", got)
	}
	if a.compose.Value() != "" {
		t.Fatalf("editor result leaked into channel compose: %q", a.compose.Value())
	}
}

func TestReduceEditorFinished_MissingFileLeavesComposeUntouched(t *testing.T) {
	a := newTestAppWithMessages(t)
	a.setEditorForTest()
	a.compose.SetValue("original draft")

	reduceComposeEditorFinished(a, ComposeEditorFinishedMsg{Panel: PanelMessages, Path: "/nonexistent/slk-compose-does-not-exist.md"})

	if got := a.compose.Value(); got != "original draft" {
		t.Fatalf("want original draft preserved on read failure, got %q", got)
	}
}

func TestApp_CtrlEOpensEditorFromInsertMode(t *testing.T) {
	a := newTestAppWithMessages(t)
	a.setEditorForTest()
	a.SetMode(ModeInsert)
	a.focusedPanel = PanelMessages
	a.composeEditor = []string{"true"} // Cmd is never invoked, so this never actually runs
	_ = a.compose.Focus()
	a.compose.SetValue("draft before editor")

	cmd := a.handleKey(tea.KeyPressMsg{Code: 'e', Mod: tea.ModCtrl})
	if cmd == nil {
		t.Fatal("want a non-nil Cmd from Ctrl+E in insert mode")
	}
	if !a.compose.EditingExternally() {
		t.Fatal("want compose locked while the editor is open")
	}
}

func TestComposeModel_UpdateIgnoresKeysWhileEditingExternally(t *testing.T) {
	a := newTestAppWithMessages(t)
	a.SetMode(ModeInsert)
	a.focusedPanel = PanelMessages
	_ = a.compose.Focus()
	a.compose.SetValue("draft")
	a.compose.SetEditingExternally(true)

	_, _ = a.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})

	if a.compose.Value() != "draft" {
		t.Fatalf("want compose locked, got %q", a.compose.Value())
	}
}

func TestOpenComposeInEditor_ClearsLockAndPlaceholder(t *testing.T) {
	a := newTestAppWithMessages(t)
	a.openComposeInEditor()
	if a.compose.EditingExternally() {
		t.Fatal("want compose unlocked after the editor exits")
	}
}

func TestReduceEditorFinished_LaunchFailureShowsToast(t *testing.T) {
	a := newTestAppWithMessages(t)
	a.setEditorForTest()
	f, err := os.CreateTemp(t.TempDir(), "slk-compose-*.md")
	if err != nil {
		t.Fatal(err)
	}
	path := f.Name()
	f.Close()

	launchErr := &exec.Error{Name: "no-such-editor", Err: exec.ErrNotFound}
	cmd := reduceComposeEditorFinished(a, ComposeEditorFinishedMsg{Panel: PanelMessages, Path: path, Err: launchErr})
	if cmd == nil {
		t.Fatal("want a toast Cmd when the editor could not be launched")
	}
}

func TestReduceEditorFinished_NonZeroExitDoesNotToast(t *testing.T) {
	a := newTestAppWithMessages(t)
	a.setEditorForTest()
	f, err := os.CreateTemp(t.TempDir(), "slk-compose-*.md")
	if err != nil {
		t.Fatal(err)
	}
	path := f.Name()
	f.Close()

	exitErr := exec.Command("false").Run() // a real *exec.ExitError
	if exitErr == nil {
		t.Skip("\"false\" did not produce a non-zero exit on this system")
	}
	cmd := reduceComposeEditorFinished(a, ComposeEditorFinishedMsg{Panel: PanelMessages, Path: path, Err: exitErr})
	if cmd != nil {
		t.Fatal("want no toast for a plain non-zero exit — trust the file over the exit code")
	}
}

func TestApp_CtrlEWithNoEditorConfiguredShowsToast(t *testing.T) {
	a := newTestAppWithMessages(t)
	a.SetMode(ModeInsert)
	a.focusedPanel = PanelMessages
	a.composeEditor = nil
	_ = a.compose.Focus()
	a.compose.SetValue("draft before editor")

	cmd := a.handleKey(tea.KeyPressMsg{Code: 'e', Mod: tea.ModCtrl})
	if cmd == nil {
		t.Fatal("want a non-nil Cmd (the toast) even with no editor configured")
	}
	if a.compose.Value() != "draft before editor" {
		t.Fatalf("draft must be untouched when no editor is configured, got %q", a.compose.Value())
	}
}

// TestApp_UpdateRoutesCtrlEThroughFullDispatch exercises the real
// tea.Program entry point (Update, not handleKey directly) — the
// reducer chain in Update runs before handleKey and could swallow a
// KeyPressMsg before it ever reaches the Ctrl+E check.
func TestApp_UpdateRoutesCtrlEThroughFullDispatch(t *testing.T) {
	a := newTestAppWithMessages(t)
	a.setEditorForTest()
	a.SetMode(ModeInsert)
	a.focusedPanel = PanelMessages
	a.composeEditor = []string{"true"}
	_ = a.compose.Focus()

	_, cmd := a.Update(tea.KeyPressMsg{Code: 'e', Mod: tea.ModCtrl})
	if cmd == nil {
		t.Fatal("want a non-nil Cmd from a.Update for Ctrl+E in insert mode")
	}
	if !a.compose.EditingExternally() {
		t.Fatal("want compose locked — something upstream of handleKey may be swallowing the key")
	}
}

// TestApp_CtrlEWorksWithNumLockModifierBit guards the actual bug:
// some terminals (e.g. Ghostty) report a NumLock/CapsLock bit
// alongside Mod even when irrelevant to the binding, which broke a
// bare `mod == tea.ModCtrl` comparison.
func TestApp_CtrlEWorksWithNumLockModifierBit(t *testing.T) {
	a := newTestAppWithMessages(t)
	a.setEditorForTest()
	a.SetMode(ModeInsert)
	a.focusedPanel = PanelMessages
	a.composeEditor = []string{"true"}
	_ = a.compose.Focus()

	cmd := a.handleKey(tea.KeyPressMsg{Code: 'e', Mod: tea.ModCtrl | tea.ModNumLock})
	if cmd == nil {
		t.Fatal("want Ctrl+E to still register with NumLock's Mod bit set")
	}
	if !a.compose.EditingExternally() {
		t.Fatal("want compose locked — the NumLock bit must not defeat the ctrl+e check")
	}
}

func TestOpenMessageInEditor_OwnMessageStartsEditAndOpensEditor(t *testing.T) {
	a := NewApp()
	a.activeChannelID = "C1"
	a.SetCurrentUserID("U_ME")
	a.messagepane.SetMessages([]messages.MessageItem{{TS: "1.0", UserID: "U_ME", Text: "my message"}})
	a.focusedPanel = PanelMessages
	a.SetComposeEditor([]string{"vim"})

	var (
		wrote  string
		doneFn func(err error) core.Msg
	)
	a.SetEditorService(core.NewEditorService(
		func(text string) (string, error) { wrote = text; return "/tmp/draft.md", nil },
		func(argv []string, path string, done func(err error) core.Msg) core.Cmd {
			doneFn = done
			return func() core.Msg { return nil }
		},
		func(path string) (string, error) { return "edited in vim\n", nil },
	))

	cmd := a.openMessageInEditor()
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if a.editing.active {
		t.Fatal("own-message ctrl-e should not enter compose edit mode")
	}
	if got := a.compose.Value(); got != "" {
		t.Fatalf("compose = %q, want unchanged", got)
	}
	if wrote != "my message" {
		t.Fatalf("editor draft = %q, want message text", wrote)
	}
	if doneFn == nil {
		t.Fatal("expected external editor callback to be captured")
	}

	msg := doneFn(nil)
	finished, ok := msg.(MessageEditorFinishedMsg)
	if !ok {
		t.Fatalf("done() = %T, want MessageEditorFinishedMsg", msg)
	}
	if finished.ChannelID != "C1" || finished.TS != "1.0" {
		t.Fatalf("finished target = %s/%s, want C1/1.0", finished.ChannelID, finished.TS)
	}
	cmd = reduceMessageEditorFinished(a, finished)
	if cmd == nil {
		t.Fatal("expected edit send cmd")
	}
	out := cmd()
	em, ok := out.(EditMessageMsg)
	if !ok {
		t.Fatalf("result = %T, want EditMessageMsg", out)
	}
	if em.ChannelID != "C1" || em.TS != "1.0" || em.NewText != "edited in vim" {
		t.Fatalf("edit = %+v, want C1/1.0/edited in vim", em)
	}
}

type exitErr struct{ code int }

func (e exitErr) Error() string { return "exit status 1" }
func (e exitErr) ExitCode() int { return e.code }

func TestOpenMessageInEditor_OwnMessageAbortedByEditorError(t *testing.T) {
	a := NewApp()
	a.activeChannelID = "C1"
	a.SetCurrentUserID("U_ME")
	a.messagepane.SetMessages([]messages.MessageItem{{TS: "1.0", UserID: "U_ME", Text: "my message"}})
	a.focusedPanel = PanelMessages
	a.SetComposeEditor([]string{"vim"})

	var doneFn func(err error) core.Msg
	a.SetEditorService(core.NewEditorService(
		func(text string) (string, error) { return "/tmp/draft.md", nil },
		func(argv []string, path string, done func(err error) core.Msg) core.Cmd {
			doneFn = done
			return func() core.Msg { return nil }
		},
		func(path string) (string, error) { return "intermediate save\n", nil },
	))

	_ = a.openMessageInEditor()
	if doneFn == nil {
		t.Fatal("expected editor callback")
	}
	cmd := reduceMessageEditorFinished(a, doneFn(exitErr{code: 1}).(MessageEditorFinishedMsg))
	if cmd == nil {
		t.Fatal("expected toast cmd")
	}
	msg := cmd()
	if _, ok := msg.(EditMessageMsg); ok {
		t.Fatal("aborted editor exit must not send edit")
	}
}

func TestOpenMessageInEditor_HiddenChannelPaneRefused(t *testing.T) {
	a := NewApp()
	a.activeChannelID = "C1"
	a.SetCurrentUserID("U_ME")
	a.messagepane.SetMessages([]messages.MessageItem{{TS: "1.0", UserID: "U_ME", Text: "my message"}})
	a.focusedPanel = PanelMessages
	a.view = ViewThreads
	a.SetComposeEditor([]string{"vim"})

	called := false
	a.SetEditorService(core.NewEditorService(
		func(text string) (string, error) { called = true; return "/tmp/draft.md", nil },
		func(argv []string, path string, done func(err error) core.Msg) core.Cmd {
			return func() core.Msg { return nil }
		},
		func(path string) (string, error) { return "", nil },
	))

	_ = a.openMessageInEditor()
	if called {
		t.Fatal("ctrl-e must not act on hidden channel pane selection")
	}
}

func TestOpenMessageInEditor_OwnMessageBlockedWhileUploading(t *testing.T) {
	a := NewApp()
	a.activeChannelID = "C1"
	a.SetCurrentUserID("U_ME")
	a.messagepane.SetMessages([]messages.MessageItem{{TS: "1.0", UserID: "U_ME", Text: "my message"}})
	a.focusedPanel = PanelMessages
	a.SetComposeEditor([]string{"vim"})
	a.compose.SetUploading(true)

	cmd := a.openMessageInEditor()
	if cmd == nil {
		t.Fatal("expected toast cmd")
	}
	if a.editing.active {
		t.Fatal("should not start edit while uploading")
	}
}
func TestOpenMessageInEditor_DeletedOwnMessageRefused(t *testing.T) {
	a := NewApp()
	a.activeChannelID = "C1"
	a.SetCurrentUserID("U_ME")
	a.messagepane.SetMessages([]messages.MessageItem{{TS: "1.0", UserID: "U_ME", Text: "my message", Deleted: true}})
	a.focusedPanel = PanelMessages
	a.SetComposeEditor([]string{"vim"})

	cmd := a.openMessageInEditor()
	if cmd == nil {
		t.Fatal("expected toast cmd")
	}
	if a.editing.IsActive() {
		t.Fatal("deleted message must not enter edit mode")
	}
}

func TestOpenMessageInEditor_OtherUsersMessageOpensViewer(t *testing.T) {
	a := NewApp()
	a.activeChannelID = "C1"
	a.SetCurrentUserID("U_ME")
	a.messagepane.SetMessages([]messages.MessageItem{{TS: "1.0", UserID: "U_OTHER", Text: "their message"}})
	a.focusedPanel = PanelMessages
	a.SetComposeEditor([]string{"vim"})

	var wrote string
	a.SetEditorService(core.NewEditorService(
		func(text string) (string, error) { wrote = text; return "/tmp/draft.md", nil },
		func(argv []string, path string, done func(err error) core.Msg) core.Cmd {
			return func() core.Msg { return nil }
		},
		func(path string) (string, error) { return "", nil },
	))

	cmd := a.openMessageInEditor()
	if cmd == nil {
		t.Fatal("expected cmd")
	}
	if a.editing.active {
		t.Fatal("should not start editing someone else's message")
	}
	if wrote != "their message" {
		t.Fatalf("viewer draft = %q, want message text", wrote)
	}
}
