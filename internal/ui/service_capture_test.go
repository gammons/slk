package ui

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/ui/messages"
)

// A workspace switch can replace the App's services (SetWorkspaceActivated),
// so work that runs later, in a tea.Cmd or a goroutine, must use the service
// its reducer read. Reading the App's field when it runs would send a
// message queued in one account from another.

// machineServices are the service fields that act on this computer, not on
// an account. cmd/slk sets them once.
var machineServices = map[string]bool{"desktop": true, "editor": true}

func TestDeferredWorkCapturesItsServices(t *testing.T) {
	var files []*ast.File
	var fset *token.FileSet
	walkGoFiles(t, ".", func(rel string, f *ast.File, fs *token.FileSet) {
		if filepath.Dir(rel) == "." {
			files, fset = append(files, f), fs
		}
	})
	fields := appServiceFields(files)
	for _, want := range []string{"channels", "messageSvc", "threads", "reactions", "files"} {
		if !fields[want] {
			t.Errorf("App.%s is not seen as a service field; has App or this test changed?", want)
		}
	}
	for _, problem := range lateServiceReads(fset, files, fields) {
		t.Error(problem)
	}
}

// The check itself has to catch each way of getting this wrong.
func TestLateServiceReadsCatches(t *testing.T) {
	const decls = `package ui
type App struct {
	channels core.ChannelService
	desktop  core.DesktopService
}
func (a *App) refetch() { a.channels.Fetch() }
func (a *App) indirect() { a.refetch() }
func (a *App) fetchCmd() tea.Cmd {
	channels := a.channels
	return func() tea.Msg { return channels.Fetch() }
}
`
	for _, tc := range []struct {
		name, body string
		late       bool
	}{
		{"field read in a command", `return func() tea.Msg { return a.channels.Fetch() }`, true},
		{"field read in a tick", `return tea.Tick(d, func(time.Time) tea.Msg { return a.channels.Fetch() })`, true},
		{"field read in a goroutine", `go func() { a.channels.Fetch() }(); return nil`, true},
		{"capture inside the command", `return func() tea.Msg { s := a.channels; return s.Fetch() }`, true},
		{"field read in a core command", `return teaCmd(func() core.Msg { return a.channels.Fetch() })`, true},
		{"function nested in a command", `return func() tea.Msg { f := func() { a.channels.Fetch() }; f(); return nil }`, true},
		{"method that reads the field", `return func() tea.Msg { a.refetch(); return nil }`, true},
		{"method that calls such a method", `return func() tea.Msg { a.indirect(); return nil }`, true},
		{"capture in the reducer", `s := a.channels; return func() tea.Msg { return s.Fetch() }`, false},
		{"helper run by the reducer", `f := func() tea.Cmd { s := a.channels; return func() tea.Msg { return s.Fetch() } }; return f()`, false},
		{"method called by the reducer", `a.refetch(); return a.fetchCmd()`, false},
		{"service of this computer", `return func() tea.Msg { return a.desktop.Open() }`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, "x.go", decls+"func (a *App) reduce() tea.Cmd {\n"+tc.body+"\n}\n", parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			files := []*ast.File{f}
			got := lateServiceReads(fset, files, appServiceFields(files))
			if (len(got) > 0) != tc.late {
				t.Errorf("problems = %q, want any: %v", got, tc.late)
			}
		})
	}
}

// The reducers are function literals in package-level vars.
func TestLateServiceReadsLooksInsideVars(t *testing.T) {
	const src = `package ui
type App struct{ channels core.ChannelService }
var reduce = reducerFunc(func(a *App, msg tea.Msg) (tea.Cmd, bool) {
	return func() tea.Msg { return a.channels.Fetch() }, true
})
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "x.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	files := []*ast.File{f}
	if got := lateServiceReads(fset, files, appServiceFields(files)); len(got) != 1 {
		t.Errorf("problems = %q, want one", got)
	}
}

// appServiceFields returns the App's core.*Service fields, less
// machineServices.
func appServiceFields(files []*ast.File) map[string]bool {
	fields := map[string]bool{}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			spec, ok := n.(*ast.TypeSpec)
			if !ok || spec.Name.Name != "App" {
				return true
			}
			st, ok := spec.Type.(*ast.StructType)
			if !ok {
				return true
			}
			for _, field := range st.Fields.List {
				typ, ok := field.Type.(*ast.SelectorExpr)
				if !ok || !isIdent(typ.X, "core") || !strings.HasSuffix(typ.Sel.Name, "Service") {
					continue
				}
				for _, name := range field.Names {
					if !machineServices[name.Name] {
						fields[name.Name] = true
					}
				}
			}
			return false
		})
	}
	return fields
}

// lateServiceReads reports each place where deferred code (a function
// literal returning tea.Msg or core.Msg, or a go statement) reads one of the App's
// service fields, or calls an App method that reads one before returning.
// It goes by names, not types: it does not follow an App handed to another
// function or stored under another name.
func lateServiceReads(fset *token.FileSet, files []*ast.File, fields map[string]bool) []string {
	// Methods that read a service while they run, mapped to the field.
	// What a method reads only in a command it returns is not counted
	// here; that command is checked on its own.
	reads := map[string]string{}
	for changed := true; changed; {
		changed = false
		eachDecl(files, func(decl ast.Decl, app map[string]bool) {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || fn.Recv == nil || !isAppPointer(fn.Recv.List[0].Type) {
				return
			}
			appSelectors(fn.Body, app, false, func(sel *ast.SelectorExpr) {
				field := reads[sel.Sel.Name]
				if fields[sel.Sel.Name] {
					field = sel.Sel.Name
				}
				if field != "" && reads[fn.Name.Name] == "" {
					reads[fn.Name.Name] = field
					changed = true
				}
			})
		})
	}

	found := map[string]bool{}
	eachDecl(files, func(decl ast.Decl, app map[string]bool) {
		ast.Inspect(decl, func(n ast.Node) bool {
			if !isDeferred(n) {
				return true
			}
			appSelectors(n, app, true, func(sel *ast.SelectorExpr) {
				name := sel.Sel.Name
				switch {
				case fields[name]:
					found[fmt.Sprintf("%s: App.%s is read when the command runs; capture it in the reducer first",
						fset.Position(sel.Pos()), name)] = true
				case reads[name] != "":
					found[fmt.Sprintf("%s: App.%s reads App.%s when the command runs; capture the service in the reducer first",
						fset.Position(sel.Pos()), name, reads[name])] = true
				}
			})
			return false
		})
	})
	problems := make([]string, 0, len(found))
	for p := range found {
		problems = append(problems, p)
	}
	sort.Strings(problems)
	return problems
}

// eachDecl visits every top-level declaration (the reducers are function
// literals in vars, not funcs) with the names its *App receiver and
// parameters have, those of function literals inside it included.
func eachDecl(files []*ast.File, visit func(decl ast.Decl, app map[string]bool)) {
	for _, f := range files {
		for _, decl := range f.Decls {
			app := map[string]bool{}
			ast.Inspect(decl, func(n ast.Node) bool {
				if field, ok := n.(*ast.Field); ok && isAppPointer(field.Type) {
					for _, name := range field.Names {
						app[name.Name] = true
					}
				}
				return true
			})
			visit(decl, app)
		}
	}
}

// appSelectors visits each a.name under root where a is an App, going into
// deferred code only when deferred is set.
func appSelectors(root ast.Node, app map[string]bool, deferred bool, visit func(*ast.SelectorExpr)) {
	ast.Inspect(root, func(n ast.Node) bool {
		if n != root && !deferred && isDeferred(n) {
			return false
		}
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if x, ok := sel.X.(*ast.Ident); ok && app[x.Name] {
				visit(sel)
			}
		}
		return true
	})
}

func isDeferred(n ast.Node) bool {
	switch n := n.(type) {
	case *ast.GoStmt:
		return true
	case *ast.FuncLit:
		res := n.Type.Results
		if res == nil || len(res.List) != 1 {
			return false
		}
		sel, ok := res.List[0].Type.(*ast.SelectorExpr)
		return ok && (isIdent(sel.X, "tea") || isIdent(sel.X, "core")) && sel.Sel.Name == "Msg"
	}
	return false
}

func isAppPointer(e ast.Expr) bool {
	star, ok := e.(*ast.StarExpr)
	return ok && isIdent(star.X, "App")
}

func isIdent(e ast.Expr, name string) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == name
}

// A command built in one workspace and run after the App has switched to
// another still uses the first one's account. Uploads are not here: the App
// refuses to switch during one.
func TestCommandsKeepTheirAccountAcrossASwitch(t *testing.T) {
	update := func(msg tea.Msg) func(*App) tea.Cmd {
		return func(a *App) tea.Cmd {
			_, cmd := a.Update(msg)
			return cmd
		}
	}
	for _, tc := range []struct {
		name  string
		build func(a *App) tea.Cmd
	}{
		{"send", update(SendMessageMsg{ChannelID: "C1", Text: "hi"})},
		{"thread reply", update(SendThreadReplyMsg{ChannelID: "C1", ThreadTS: "1.0", Text: "hi"})},
		{"edit", update(EditMessageMsg{ChannelID: "C1", TS: "1.0", NewText: "hi"})},
		{"delete", update(DeleteMessageMsg{ChannelID: "C1", TS: "1.0"})},
		{"mark unread", update(MarkUnreadMsg{ChannelID: "C1", BoundaryTS: "1.0"})},
		{"react", func(a *App) tea.Cmd {
			return a.toggleReactionOnMessageItem("C1", messages.MessageItem{TS: "1.0"}, "eyes")
		}},
		{"remove a reaction", func(a *App) tea.Cmd {
			return a.toggleReactionOnMessageItem("C1", messages.MessageItem{TS: "1.0",
				Reactions: []messages.ReactionItem{{Emoji: "eyes", Count: 1, HasReacted: true}}}, "eyes")
		}},
		{"download", func(a *App) tea.Cmd { return a.downloadFileCmd(messages.Attachment{Name: "f"}) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newTestApp(t, withActiveTeam("T1"), withActiveChannel("C1"))
			used := make(chan string, 8)
			installAccount(a, "T1", used)
			a.SetWorkspaceActivated(func(team string) { installAccount(a, team, used) })

			cmd := tc.build(a)
			a.Update(WorkspaceSwitchedMsg{TeamID: "T2"})
			if a.activeTeamID != "T2" {
				t.Fatalf("active team = %q, want T2", a.activeTeamID)
			}
			if got := deliveredMsgs[accountUsedMsg](t, withAccountReport(cmd, used))[0]; got != "T1" {
				t.Errorf("used account %s, want T1", got)
			}
		})
	}
}

// accountUsedMsg names the account whose service a command called.
type accountUsedMsg string

// withAccountReport runs cmd's whole tree and reports the first account used.
func withAccountReport(cmd tea.Cmd, used <-chan string) tea.Cmd {
	return func() tea.Msg {
		go deliverFirst(cmd, make(chan struct{}, 1))
		return accountUsedMsg(<-used)
	}
}

// installAccount gives a services that report account on used.
func installAccount(a *App, account string, used chan<- string) {
	report := func() core.Msg { used <- account; return nil }
	a.SetMessageService(core.NewMessageService(core.MessageServiceFuncs{
		Send:   func(ids.ChannelID, string) core.Msg { return report() },
		Edit:   func(ids.ChannelID, ids.MessageTS, string) core.Msg { return report() },
		Delete: func(ids.ChannelID, ids.MessageTS) core.Msg { return report() },
		MarkUnread: func(ids.ChannelID, ids.ThreadTS, ids.MessageTS, int) core.Msg {
			return report()
		},
	}))
	a.SetThreadService(core.NewThreadService(core.ThreadServiceFuncs{
		SendReply: func(ids.ChannelID, ids.ThreadTS, string, bool) core.Msg { return report() },
	}))
	react := func(ids.ChannelID, ids.MessageTS, string) error { report(); return nil }
	a.SetReactionService(core.NewReactionService(react, react, nil, nil))
	a.SetFileService(core.NewFileService(nil,
		func(context.Context, string, string) (string, error) {
			report()
			return "", errors.New("no download in tests")
		}))
}
