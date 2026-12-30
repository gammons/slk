package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/core"
)

func TestExecuteCommand_EmptyIsNoop(t *testing.T) {
	a := NewApp()
	if cmd := executeCommand(a, "   "); cmd != nil {
		t.Fatal("empty command line should be a no-op")
	}
	if a.mode != ModeNormal {
		t.Fatalf("mode = %v, want ModeNormal", a.mode)
	}
}

func TestExecuteCommand_UnknownShowsToast(t *testing.T) {
	a := NewApp()
	cmd := executeCommand(a, "bogus")
	if cmd == nil {
		t.Fatal("unknown command should return the toast-clear cmd")
	}
	if out := a.statusbar.View(120); !strings.Contains(out, "Unknown command: bogus") {
		t.Fatalf("expected unknown-command toast, got:\n%s", out)
	}
}

func TestExecuteCommand_WSOpensWorkspaceFinder(t *testing.T) {
	a := NewApp()
	_ = executeCommand(a, "ws")
	if a.mode != ModeWorkspaceFinder {
		t.Fatalf("mode = %v, want ModeWorkspaceFinder", a.mode)
	}
}

func TestExecuteCommand_TrimsAndIgnoresArgs(t *testing.T) {
	a := NewApp()
	_ = executeCommand(a, "  ws   extra  ")
	if a.mode != ModeWorkspaceFinder {
		t.Fatalf("mode = %v, want ModeWorkspaceFinder", a.mode)
	}
}

func TestDispatchCommand_FieldsAndRest(t *testing.T) {
	var got commandArgs
	table := map[string]commandFunc{
		"echo": func(_ *App, args commandArgs) tea.Cmd { got = args; return nil },
	}
	_ = dispatchCommand(NewApp(), table, "  echo  one  two\nthree ", nil)
	if strings.Join(got.Fields, "|") != "one|two|three" {
		t.Errorf("Fields = %q, want [one two three]", got.Fields)
	}
	if got.Rest != "one  two\nthree " {
		t.Errorf("Rest = %q, want the raw remainder with inner whitespace kept", got.Rest)
	}
}

func TestDispatchCommand_UnknownFallback(t *testing.T) {
	var gotName string
	var gotArgs commandArgs
	_ = dispatchCommand(NewApp(), map[string]commandFunc{}, "nope a b", func(_ *App, name string, args commandArgs) tea.Cmd {
		gotName, gotArgs = name, args
		return nil
	})
	if gotName != "nope" || gotArgs.Rest != "a b" {
		t.Errorf("unknown(%q, %+v), want (nope, Rest \"a b\")", gotName, gotArgs)
	}
}

func TestDispatchCommand_EmptyIsNoop(t *testing.T) {
	called := false
	cmd := dispatchCommand(NewApp(), map[string]commandFunc{}, " \n ", func(*App, string, commandArgs) tea.Cmd {
		called = true
		return nil
	})
	if cmd != nil || called {
		t.Error("empty line should neither return a cmd nor reach unknown")
	}
}

// Rest and Fields agree on what whitespace is: a non-breaking space
// before the name or after it is skipped like an ASCII one.
func TestSplitCommandLine_UnicodeSpace(t *testing.T) {
	name, args, ok := splitCommandLine("\u00a0ws\u00a0a  b")
	if !ok || name != "ws" {
		t.Fatalf("splitCommandLine = (%q, %v), want ws", name, ok)
	}
	if args.Rest != "a  b" || strings.Join(args.Fields, "|") != "a|b" {
		t.Errorf("args = %+v, want Rest \"a  b\" and Fields [a b]", args)
	}
}

func TestExecuteCommand_SearchOpensWorkspaceSearch(t *testing.T) {
	a := NewApp()
	_ = executeCommand(a, "search")
	if a.mode != ModeWorkspaceSearch {
		t.Fatalf("mode = %v, want ModeWorkspaceSearch", a.mode)
	}
	if !a.searchResults.IsVisible() {
		t.Fatal("workspace search modal should be visible")
	}
	if a.searchResults.Loading() {
		t.Fatal("search with no query should not submit")
	}
}

func TestExecuteCommand_SearchWithQuerySubmits(t *testing.T) {
	a := NewApp()
	var got string
	a.SetSearchService(core.NewSearchService(core.SearchServiceFuncs{
		SearchWorkspace: func(query string) core.Msg {
			got = query
			return WorkspaceSearchResultsMsg{Query: query}
		},
	}))
	cmd := executeCommand(a, "search from:@alice deploy")
	if a.mode != ModeWorkspaceSearch {
		t.Fatalf("mode = %v, want ModeWorkspaceSearch", a.mode)
	}
	if !a.searchResults.IsVisible() || !a.searchResults.Loading() {
		t.Fatalf("modal visible=%v loading=%v, want visible+loading", a.searchResults.IsVisible(), a.searchResults.Loading())
	}
	if a.searchResults.Query() != "from:@alice deploy" {
		t.Fatalf("query = %q, want %q", a.searchResults.Query(), "from:@alice deploy")
	}
	if cmd == nil {
		t.Fatal("search with query should dispatch a search command")
	}
	msg := cmd()
	if _, ok := msg.(WorkspaceSearchResultsMsg); !ok {
		t.Fatalf("cmd() = %T, want WorkspaceSearchResultsMsg", msg)
	}
	if got != "from:@alice deploy" {
		t.Fatalf("search query = %q, want %q", got, "from:@alice deploy")
	}
}
