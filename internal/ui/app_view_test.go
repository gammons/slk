package ui

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/core/blocks"
)

var errAppViewPress = errors.New("invalid_arguments")

// fakeAppViewService records modal fetches and presses and answers them
// with the test's view.
type fakeAppViewService struct {
	view     *core.AppView
	fetchErr error

	fetched    []string
	pressed    []core.AppHomeAction
	viewIDs    []string
	serviceIDs []string
}

func (f *fakeAppViewService) service() core.AppViewService {
	return core.NewAppViewService(core.AppViewServiceFuncs{
		Fetch: func(teamID, viewID string) core.Msg {
			f.fetched = append(f.fetched, viewID)
			if f.fetchErr != nil {
				return AppViewLoadedMsg{TeamID: teamID, ViewID: viewID, Err: f.fetchErr}
			}
			return AppViewLoadedMsg{TeamID: teamID, ViewID: viewID, View: f.view}
		},
		Press: func(teamID, viewID, serviceID string, action core.AppHomeAction) error {
			f.pressed = append(f.pressed, action)
			f.viewIDs = append(f.viewIDs, viewID)
			f.serviceIDs = append(f.serviceIDs, serviceID)
			return nil
		},
	})
}

func appViewFixture() *core.AppView {
	return &core.AppView{
		ViewID:     "V1",
		TeamID:     "T1",
		AppID:      "A1",
		ServiceID:  "B1",
		Title:      "AI Budget Support",
		CloseLabel: "Close",
		Blocks: []blocks.Block{
			blocks.HeaderBlock{Text: "Your AI Budget"},
			blocks.SectionBlock{Text: "Budget: $400"},
			blocks.ActionsBlock{BlockID: "b1", Elements: []blocks.ActionElement{
				{Kind: "button", Label: "Request budget increase", ActionID: "req_open", Value: "req_open"},
			}},
		},
		Actions: []core.AppHomeAction{
			{ActionID: "req_open", BlockID: "b1", Label: "Request budget increase", Value: "req_open"},
		},
	}
}

func TestAppViewOpenedShowsTheDialog(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: appViewFixture()})

	if a.mode != ModeAppView {
		t.Fatalf("mode = %v, want ModeAppView", a.mode)
	}
	plain := ansi.Strip(a.View().Content)
	for _, want := range []string{"AI Budget Support", "Your AI Budget", "Budget: $400", "b buttons", "esc close"} {
		if !strings.Contains(plain, want) {
			t.Errorf("frame missing %q", want)
		}
	}
}

func TestAppViewOpened_OtherWorkspaceIgnored(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"))
	a.Update(AppViewOpenedMsg{TeamID: "T2", View: appViewFixture()})
	if a.mode != ModeNormal || a.appView.Current() != nil {
		t.Fatalf("mode = %v view = %v, want the dialog ignored", a.mode, a.appView.Current())
	}
}

func TestAppViewEscapeDismisses(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: appViewFixture()})
	a.Update(keyCode(tea.KeyEscape))

	if a.mode != ModeNormal {
		t.Errorf("mode = %v, want ModeNormal", a.mode)
	}
	if a.appView.Current() != nil {
		t.Error("the dialog was not cleared")
	}
	if strings.Contains(ansi.Strip(a.View().Content), "AI Budget Support") {
		t.Error("the dialog is still drawn")
	}
}

func TestAppViewScrolling(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withSize(80, 20))
	var all []blocks.Block
	for i := 1; i <= 40; i++ {
		all = append(all, blocks.SectionBlock{Text: "row " + strconv.Itoa(i)})
	}
	v := appViewFixture()
	v.Blocks = all
	a.appView.SetView(v)
	a.SetMode(ModeAppView)
	a.View() // size the dialog

	a.Update(keyPress('j'))
	afterJ := ansi.Strip(a.View().Content)
	if !strings.Contains(afterJ, "row 2") {
		t.Errorf("j did not scroll the dialog; frame:\n%s", afterJ)
	}
	a.Update(keyPress('G'))
	if strings.Contains(ansi.Strip(a.View().Content), "row 1") {
		t.Error("G did not scroll to the end")
	}
	a.Update(keyPress('g'))
	if got := ansi.Strip(a.View().Content); !strings.Contains(got, "row 1") {
		t.Errorf("g did not scroll back to the start; frame:\n%s", got)
	}
}

// Slack normally sends view_updated with the whole view; when it sends
// view:null the App asks the service for it.
func TestAppViewUpdatedWithoutAViewIsFetched(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	fake := &fakeAppViewService{view: appViewFixture()}
	a.SetAppViewService(fake.service())
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: appViewFixture()})

	_, cmd := a.Update(AppViewNeedsRefreshMsg{TeamID: "T1", ViewID: "V1"})
	if cmd == nil {
		t.Fatal("no fetch was started")
	}
	a.Update(cmd())
	if len(fake.fetched) != 1 || fake.fetched[0] != "V1" {
		t.Fatalf("fetches = %v, want one for V1", fake.fetched)
	}
	if a.appView.Current() == nil || a.appView.Current().ViewID != "V1" {
		t.Error("the fetched view was not installed")
	}
}

func TestAppViewUpdatedReplacesTheContent(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: appViewFixture()})

	next := appViewFixture()
	next.Blocks = []blocks.Block{blocks.SectionBlock{Text: "Request submitted"}}
	a.Update(AppViewLoadedMsg{TeamID: "T1", ViewID: "V1", View: next})
	plain := ansi.Strip(a.View().Content)
	if !strings.Contains(plain, "Request submitted") {
		t.Error("the updated content is not drawn")
	}
}

// A fetch result for a view the user dismissed must not reopen the
// dialog.
func TestAppViewLoadAfterDismissIsIgnored(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"))
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: appViewFixture()})
	a.Update(keyCode(tea.KeyEscape))

	a.Update(AppViewLoadedMsg{TeamID: "T1", ViewID: "V1", View: appViewFixture()})
	if a.mode != ModeNormal || a.appView.Current() != nil {
		t.Errorf("mode = %v view = %v, want the result ignored", a.mode, a.appView.Current())
	}
}

func TestAppViewButtonChooserPresses(t *testing.T) {
	shortAppViewRefetch(t)
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	fake := &fakeAppViewService{view: appViewFixture()}
	a.SetAppViewService(fake.service())
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: appViewFixture()})

	a.Update(keyPress('b'))
	if a.mode != ModeConfirm {
		t.Fatalf("mode = %v, want ModeConfirm for the chooser", a.mode)
	}
	if !strings.Contains(ansi.Strip(a.View().Content), "Request budget increase") {
		t.Fatal("the chooser does not list the dialog's button")
	}
	if !strings.Contains(ansi.Strip(a.View().Content), "AI Budget S") {
		t.Errorf("the dialog is not drawn behind the chooser; frame:\n%s", ansi.Strip(a.View().Content))
	}

	pressKey(t, a, keyPress('1'))
	if len(fake.pressed) != 1 || fake.pressed[0].ActionID != "req_open" {
		t.Fatalf("presses = %v, want one for req_open", fake.pressed)
	}
	if fake.viewIDs[0] != "V1" || fake.serviceIDs[0] != "B1" {
		t.Errorf("press named view %q service %q, want V1 B1", fake.viewIDs[0], fake.serviceIDs[0])
	}
	if a.mode != ModeAppView {
		t.Errorf("mode = %v after the chooser, want ModeAppView", a.mode)
	}
}

func TestAppViewButtonPressErrorToasts(t *testing.T) {
	shortAppViewRefetch(t)
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	a.SetAppViewService(core.NewAppViewService(core.AppViewServiceFuncs{
		Press: func(teamID, viewID, serviceID string, action core.AppHomeAction) error {
			return errAppViewPress
		},
	}))
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: appViewFixture()})

	pressKey(t, a, keyPress('b'))
	pressKey(t, a, keyPress('1'))
	if got := statusbarText(a); !strings.Contains(got, "Request budget increase") {
		t.Errorf("toast = %q, want one naming the button", got)
	}
}

func TestAppViewButtonClickPresses(t *testing.T) {
	shortAppViewRefetch(t)
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	fake := &fakeAppViewService{view: appViewFixture()}
	a.SetAppViewService(fake.service())
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: appViewFixture()})

	// The dialog draws its buttons as "[ label ]"; click the label.
	row, col := -1, -1
	for y, line := range strings.Split(ansi.Strip(a.View().Content), "\n") {
		if i := strings.Index(line, "Request budget increase"); i >= 0 {
			row, col = y, ansi.StringWidth(line[:i])
			break
		}
	}
	if row < 0 {
		t.Fatal("the dialog does not draw its button")
	}

	_, cmd := a.Update(tea.MouseClickMsg{X: col, Y: row, Button: tea.MouseLeft})
	if cmd == nil {
		t.Fatal("the click did not press anything")
	}
	a.Update(cmd())
	if len(fake.pressed) != 1 || fake.pressed[0].ActionID != "req_open" {
		t.Fatalf("presses = %v, want one for req_open", fake.pressed)
	}
	if a.mode != ModeAppView {
		t.Errorf("mode = %v after the click, want ModeAppView", a.mode)
	}
}

func TestAppViewOutsideClickDismisses(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: appViewFixture()})
	a.View()

	a.Update(tea.MouseClickMsg{X: 0, Y: 0, Button: tea.MouseLeft})
	if a.mode != ModeNormal || a.appView.Current() != nil {
		t.Errorf("mode = %v view = %v, want the outside click to dismiss", a.mode, a.appView.Current())
	}
}

// An inline update refreshes the dialog but must not reopen one the
// user has dismissed.
func TestAppViewInlineUpdateAfterDismissIsIgnored(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: appViewFixture()})
	a.Update(keyCode(tea.KeyEscape))

	next := appViewFixture()
	next.Blocks = []blocks.Block{blocks.SectionBlock{Text: "Request submitted"}}
	a.Update(AppViewUpdatedMsg{TeamID: "T1", View: next})
	if a.mode != ModeNormal || a.appView.Current() != nil {
		t.Errorf("mode = %v view = %v, want the update ignored", a.mode, a.appView.Current())
	}
}

func TestAppViewInlineUpdateReplacesContent(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: appViewFixture()})

	next := appViewFixture()
	next.Blocks = []blocks.Block{blocks.SectionBlock{Text: "Request submitted"}}
	a.Update(AppViewUpdatedMsg{TeamID: "T1", View: next})
	plain := ansi.Strip(a.View().Content)
	if !strings.Contains(plain, "Request submitted") {
		t.Error("the updated content is not drawn")
	}
}

// A view update while the button chooser is open takes the dialog (and
// the keyboard) back instead of leaving the chooser drawn with dead
// keys.
func TestAppViewInlineUpdateTakesBackTheChooser(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: appViewFixture()})
	a.Update(keyPress('b'))
	if a.mode != ModeConfirm {
		t.Fatalf("mode = %v, want the chooser", a.mode)
	}

	next := appViewFixture()
	next.Blocks = []blocks.Block{blocks.SectionBlock{Text: "Request submitted"}}
	a.Update(AppViewUpdatedMsg{TeamID: "T1", View: next})
	if a.mode != ModeAppView {
		t.Errorf("mode = %v, want ModeAppView", a.mode)
	}
	if a.confirmPrompt.IsVisible() {
		t.Error("the chooser is still visible")
	}
	if strings.Contains(ansi.Strip(a.View().Content), "Dialog buttons") {
		t.Error("the chooser is still drawn")
	}
}

// A fetch that started before a newer inline update must not overwrite
// the newer content when it lands.
func TestAppViewStaleFetchIsIgnored(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: appViewFixture()})

	next := appViewFixture()
	next.Blocks = []blocks.Block{blocks.SectionBlock{Text: "fresh content"}}
	a.Update(AppViewUpdatedMsg{TeamID: "T1", View: next})

	stale := appViewFixture()
	stale.Blocks = []blocks.Block{blocks.SectionBlock{Text: "stale content"}}
	a.Update(AppViewLoadedMsg{TeamID: "T1", ViewID: "V1", View: stale, Gen: 1})
	plain := ansi.Strip(a.View().Content)
	if !strings.Contains(plain, "fresh content") || strings.Contains(plain, "stale content") {
		t.Errorf("the stale fetch replaced newer content; frame:\n%s", plain)
	}
}

// Slack's confirmation step runs before the link opens: a URL button
// with a confirm must ask first, and its accept opens the link.
func TestAppViewConfirmsURLButtons(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	fake := &fakeAppViewService{view: appViewFixture()}
	a.SetAppViewService(fake.service())
	act := core.AppHomeAction{
		ActionID: "docs", BlockID: "b1", Label: "Docs", URL: "https://example.com",
		Confirm: &core.AppHomeConfirm{Title: "Open docs?", Text: "Leaves slk.", OKText: "Open", DismissText: "Cancel"},
	}
	a.appView.SetView(&core.AppView{ViewID: "V1", Title: "Dialog", Actions: []core.AppHomeAction{act}})
	a.SetMode(ModeAppView)

	if cmd := a.clickAppViewAction(0); cmd != nil {
		t.Fatal("the click opened the link without asking")
	}
	if a.mode != ModeConfirm {
		t.Fatalf("mode = %v, want the confirmation prompt", a.mode)
	}
	choice := a.appViewConfirmChoice(act, nil)
	msg := choice.Buttons[1].Action()
	if _, ok := msg.(OpenLinkMsg); !ok {
		t.Errorf("confirmation accept returned %T, want OpenLinkMsg", msg)
	}
	if len(fake.pressed) != 0 {
		t.Errorf("pressed %v, want the link opened instead", fake.pressed)
	}
}

// Two fetches may start at the same inline generation. The first result
// must not cancel the second: they are ordered by their own sequence,
// and the later-started fetch wins.
func TestAppViewFetchesAtTheSameGenerationBothApply(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: appViewFixture()})
	gen := a.appViewGen

	first := appViewFixture()
	first.Blocks = []blocks.Block{blocks.SectionBlock{Text: "loading"}}
	a.Update(AppViewLoadedMsg{TeamID: "T1", ViewID: "V1", View: first, Gen: gen, Fetch: 1})

	second := appViewFixture()
	second.Blocks = []blocks.Block{blocks.SectionBlock{Text: "done"}}
	a.Update(AppViewLoadedMsg{TeamID: "T1", ViewID: "V1", View: second, Gen: gen, Fetch: 2})
	if plain := ansi.Strip(a.View().Content); !strings.Contains(plain, "done") {
		t.Errorf("the later fetch was dropped; frame:\n%s", plain)
	}
}

func TestAppViewOlderFetchAfterANewerOneIsDropped(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: appViewFixture()})
	gen := a.appViewGen

	newer := appViewFixture()
	newer.Blocks = []blocks.Block{blocks.SectionBlock{Text: "newer"}}
	a.Update(AppViewLoadedMsg{TeamID: "T1", ViewID: "V1", View: newer, Gen: gen, Fetch: 2})

	older := appViewFixture()
	older.Blocks = []blocks.Block{blocks.SectionBlock{Text: "older"}}
	a.Update(AppViewLoadedMsg{TeamID: "T1", ViewID: "V1", View: older, Gen: gen, Fetch: 1})
	plain := ansi.Strip(a.View().Content)
	if !strings.Contains(plain, "newer") || strings.Contains(plain, "older") {
		t.Errorf("an older fetch overwrote a newer one; frame:\n%s", plain)
	}
}

// Fetched content replaces the dialog under an open chooser: the
// chooser's actions belong to the old content and must not stay
// pressable.
func TestAppViewFetchedContentClosesTheChooser(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: appViewFixture()})
	a.Update(keyPress('b'))
	if a.mode != ModeConfirm {
		t.Fatalf("mode = %v, want the chooser", a.mode)
	}

	next := appViewFixture()
	next.Blocks = []blocks.Block{blocks.SectionBlock{Text: "from views.get"}}
	a.Update(AppViewLoadedMsg{TeamID: "T1", ViewID: "V1", View: next, Gen: a.appViewGen, Fetch: 1})
	if a.mode != ModeAppView || a.confirmPrompt.IsVisible() {
		t.Errorf("mode = %v prompt visible = %v, want the dialog back", a.mode, a.confirmPrompt.IsVisible())
	}
	if plain := ansi.Strip(a.View().Content); !strings.Contains(plain, "from views.get") {
		t.Errorf("the fetched content is not drawn; frame:\n%s", plain)
	}
}

// A view_opened arriving while a confirm prompt is up (the quit prompt,
// say) must close the prompt: it would otherwise stay drawn with the
// keys routed to the dialog underneath.
func TestAppViewOpenedClosesAnExistingPrompt(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	a.openQuitConfirm()
	if !a.confirmPrompt.IsVisible() {
		t.Fatal("precondition: the quit prompt did not open")
	}

	a.Update(AppViewOpenedMsg{TeamID: "T1", View: appViewFixture()})
	if a.confirmPrompt.IsVisible() {
		t.Error("the prompt is still visible over the dialog")
	}
	if a.mode != ModeAppView {
		t.Errorf("mode = %v, want ModeAppView", a.mode)
	}
	if strings.Contains(ansi.Strip(a.View().Content), "Quit slk?") {
		t.Error("the prompt is still drawn")
	}
}

// The prompt closed for the dialog must also be forgotten as the
// ephemeral's action dialog: otherwise deleting that message would
// find the app's own chooser later and close it.
func TestAppViewOpenedForgetsTheInterruptedPrompt(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	a.openQuitConfirm()
	a.shownPrompt = &actionPromptRef{channelID: "C1", ts: "1.0"}
	a.shownPromptInsert = true

	a.Update(AppViewOpenedMsg{TeamID: "T1", View: appViewFixture()})
	if a.shownPrompt != nil || a.shownPromptInsert {
		t.Errorf("shownPrompt = %+v insert = %v, want the old prompt forgotten",
			a.shownPrompt, a.shownPromptInsert)
	}
}

// shortAppViewRefetch keeps the post-press follow-up fetch from making
// the test wait out its real delay.
func shortAppViewRefetch(t *testing.T) {
	t.Helper()
	old := appViewRefreshDelay
	appViewRefreshDelay = time.Millisecond
	t.Cleanup(func() { appViewRefreshDelay = old })
}

// A view's input fields are editable and Enter submits them: the
// service receives the typed values, and a push answer replaces the
// dialog, a clear one closes it, and a stale answer (the dialog moved
// on) is dropped.
func TestAppViewSubmitFlow(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	view := appViewFixture()
	view.SubmitLabel = "Submit"
	view.Blocks = append(view.Blocks, blocks.InputBlock{
		BlockID: "f1", ActionID: "a1", Label: "Search", ElementKind: "plain_text_input",
	})
	var gotValues map[string]map[string]core.ViewSubmitValue
	a.setAppViewServiceForTest(func(fns *core.AppViewServiceFuncs) {
		fns.Submit = func(teamID, viewID, serviceID string, values map[string]map[string]core.ViewSubmitValue) (*core.AppView, string, map[string]string, error) {
			gotValues = values
			return view, "push", nil, nil
		}
	})
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: view})

	// i edits the first field; typing goes into it; Enter submits.
	a.Update(keyPress('i'))
	a.Update(keyPress('d'))
	a.Update(keyPress('a'))
	_, enterCmd := a.Update(keyCode(tea.KeyEnter))
	a.Update(drainCmd(enterCmd)[0])

	if got := gotValues["f1"]["a1"].Value; got != "da" {
		t.Fatalf("submitted value = %q, want da", got)
	}
	if a.mode != ModeAppView || a.appView.Current() == nil {
		t.Fatal("the pushed answer did not replace the dialog")
	}

	// A submit that answers "clear" closes the dialog.
	a.setAppViewServiceForTest(func(fns *core.AppViewServiceFuncs) {
		fns.Submit = func(teamID, viewID, serviceID string, values map[string]map[string]core.ViewSubmitValue) (*core.AppView, string, map[string]string, error) {
			return nil, "clear", nil, nil
		}
	})
	cmd := a.submitAppViewCmd()
	a.Update(drainCmd(cmd)[0])
	if a.mode != ModeNormal {
		t.Fatalf("mode = %v, want the dialog closed on clear", a.mode)
	}
}

// A submission answered with field errors keeps the dialog and the
// typed values, and surfaces the first error.
func TestAppViewSubmitErrorsKeepsDialog(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	view := appViewFixture()
	view.SubmitLabel = "Submit"
	view.Blocks = append(view.Blocks, blocks.InputBlock{
		BlockID: "f1", ActionID: "a1", Label: "Search", ElementKind: "plain_text_input",
	})
	a.setAppViewServiceForTest(func(fns *core.AppViewServiceFuncs) {
		fns.Submit = func(teamID, viewID, serviceID string, values map[string]map[string]core.ViewSubmitValue) (*core.AppView, string, map[string]string, error) {
			return nil, "errors", map[string]string{"f1": "Say why you need this"}, nil
		}
	})
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: view})
	for _, m := range pressKey(t, a, keyCode(tea.KeyEnter)) {
		a.Update(m)
	}
	if a.mode != ModeAppView {
		t.Fatalf("mode = %v, want the dialog kept", a.mode)
	}
	if !toastShows(a, "Say why you need this") {
		t.Errorf("status bar = %q, want the field error", statusbarText(a))
	}
}

// An answer for a view the dialog no longer shows is dropped.
func TestAppViewSubmitStaleDropped(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	view := appViewFixture()
	view.SubmitLabel = "Submit"
	a.setAppViewServiceForTest(func(fns *core.AppViewServiceFuncs) {
		fns.Submit = func(teamID, viewID, serviceID string, values map[string]map[string]core.ViewSubmitValue) (*core.AppView, string, map[string]string, error) {
			return view, "push", nil, nil
		}
	})
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: view})
	cmd := a.submitAppViewCmd()
	a.closeAppView() // the user dismissed while the submit was in flight
	for _, m := range drainCmd(cmd) {
		a.Update(m)
	}
	if a.appView.Current() != nil {
		t.Fatal("a stale submission reopened the dialog")
	}
}

// Tab cycles the fields of a modal form: the second field becomes
// editable, and shift+tab goes back.
func TestAppViewTabCyclesFields(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	view := appViewFixture()
	view.SubmitLabel = "Submit"
	view.Blocks = append(view.Blocks,
		blocks.InputBlock{BlockID: "f1", ActionID: "a1", ElementKind: "plain_text_input"},
		blocks.InputBlock{BlockID: "f2", ActionID: "a2", ElementKind: "plain_text_input"},
	)
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: view})

	a.Update(keyPress('i'))
	a.Update(keyCode(tea.KeyTab))
	if got := a.appView.EditingInput(); got != 1 {
		t.Fatalf("editing = %d, want the second field", got)
	}
	a.Update(keyMod(tea.KeyTab, tea.ModShift))
	if got := a.appView.EditingInput(); got != 0 {
		t.Fatalf("editing = %d, want the first field", got)
	}
}

// The editing cursor is drawn (reverse video) and the arrow keys move
// it: typing inserts where the cursor is, not only at the end.
func TestAppViewCursorDrawnAndMoves(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	view := appViewFixture()
	view.SubmitLabel = "Submit"
	view.Blocks = append(view.Blocks,
		blocks.InputBlock{BlockID: "f1", ActionID: "a1", Label: "Reason", Value: "hello", ElementKind: "plain_text_input"},
	)
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: view})

	a.Update(keyPress('i'))
	frame := a.View().Content
	if !strings.Contains(frame, "\x1b[7m") {
		t.Errorf("no reverse-video cursor in the edited field:\n%s", ansi.Strip(frame))
	}
	a.Update(keyCode(tea.KeyLeft))
	a.Update(keyPress('X'))
	if got := a.appView.InputText(0); got != "hellXo" {
		t.Errorf("text = %q, want hellXo (inserted at the moved cursor)", got)
	}
	a.Update(keyCode(tea.KeyHome))
	a.Update(keyPress('Y'))
	if got := a.appView.InputText(0); got != "YhellXo" {
		t.Errorf("text = %q, want YhellXo", got)
	}
	a.Update(keyCode(tea.KeyDelete))
	if got := a.appView.InputText(0); got != "YellXo" {
		t.Errorf("text = %q, want YellXo (delete at the cursor)", got)
	}
}

// A click on a form field starts editing that field, as the field's
// i key would; a click elsewhere in the body still selects text.
func TestAppViewClickOnFieldStartsEdit(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	view := appViewFixture()
	view.SubmitLabel = "Submit"
	// A non-text input between the fields must not shift the click's
	// index (input rows and editable fields stay aligned).
	view.Blocks = append(view.Blocks,
		blocks.InputBlock{BlockID: "f1", ActionID: "a1", Label: "Reason", ElementKind: "plain_text_input"},
		blocks.InputBlock{BlockID: "d1", Label: "When", ElementKind: "datepicker"},
		blocks.InputBlock{BlockID: "f2", ActionID: "a2", Label: "Amount", ElementKind: "number_input"},
	)
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: view})

	lines := strings.Split(ansi.Strip(a.View().Content), "\n")
	y := -1
	for i, l := range lines {
		if strings.Contains(l, "Amount") {
			y = i
			break
		}
	}
	if y < 0 {
		t.Fatalf("no Amount label in frame:\n%s", strings.Join(lines, "\n"))
	}
	w, h := a.appView.BoxSize(a.width, a.height)
	x := (a.width-w)/2 + 3
	if y >= (a.height-h)/2+h {
		t.Fatalf("label at row %d is outside the box", y)
	}
	a.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	a.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	if got := a.appView.EditingInput(); got != 1 {
		t.Fatalf("editing = %d after clicking the Amount field, want 1", got)
	}
	// Typing goes into the clicked field.
	a.Update(keyPress('5'))
	if a.appView.Current() == nil {
		t.Fatal("the dialog closed")
	}
}

// Clicking in the middle of a field's value puts the cursor where the
// click landed, so typing inserts there rather than at the end.
func TestAppViewClickInMiddleOfFieldPositionsCursor(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	view := appViewFixture()
	view.SubmitLabel = "Submit"
	view.Blocks = append(view.Blocks,
		blocks.InputBlock{BlockID: "f1", ActionID: "a1", Label: "Reason", Value: "hello world", ElementKind: "plain_text_input"},
	)
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: view})

	lines := strings.Split(ansi.Strip(a.View().Content), "\n")
	y := -1
	for i, l := range lines {
		if strings.Contains(l, "Reason") {
			y = i + 1 // the value row under the label
			break
		}
	}
	if y < 0 {
		t.Fatalf("no Reason field in frame:\n%s", strings.Join(lines, "\n"))
	}
	w, _ := a.appView.BoxSize(a.width, a.height)
	// Three cells in: the ▌ bar plus two value cells, so the cursor
	// sits before the second rune.
	x := (a.width-w)/2 + 5
	a.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	a.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	a.Update(keyPress('X'))
	if got := a.appView.InputText(0); got != "hXello world" {
		t.Errorf("text = %q, want hXello world (cursor from the click)", got)
	}
}

// Typed text never crosses to another app's form: closing the dialog
// clears it, and an unrelated app's same-shaped field starts empty.
func TestAppViewInputsDoNotLeakAcrossDialogs(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	view := appViewFixture()
	view.ServiceID = "B1"
	view.SubmitLabel = "Submit"
	view.Blocks = append(view.Blocks, blocks.InputBlock{BlockID: "f1", ActionID: "a1", ElementKind: "plain_text_input"})
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: view})
	a.Update(keyPress('i'))
	a.Update(keyPress('x'))
	a.closeAppView()

	other := appViewFixture()
	other.ServiceID = "B2"
	other.SubmitLabel = "Submit"
	other.Blocks = append(other.Blocks, blocks.InputBlock{BlockID: "f1", ActionID: "a1", ElementKind: "plain_text_input"})
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: other})
	if got := a.appView.InputText(0); got != "" {
		t.Fatalf("text = %q, want the new dialog to start empty", got)
	}
}

// A second Enter while a submission is in flight is refused, so the
// app cannot act twice.
func TestAppViewSubmitOnce(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	view := appViewFixture()
	view.SubmitLabel = "Submit"
	view.Blocks = append(view.Blocks, blocks.InputBlock{BlockID: "f1", ActionID: "a1", ElementKind: "plain_text_input"})
	calls := 0
	a.setAppViewServiceForTest(func(fns *core.AppViewServiceFuncs) {
		fns.Submit = func(teamID, viewID, serviceID string, values map[string]map[string]core.ViewSubmitValue) (*core.AppView, string, map[string]string, error) {
			calls++
			return view, "push", nil, nil
		}
	})
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: view})

	_, first := a.Update(keyCode(tea.KeyEnter))
	_, second := a.Update(keyCode(tea.KeyEnter))
	if second != nil {
		t.Fatal("a second submit was dispatched while one was in flight")
	}
	a.Update(drainCmd(first)[0])
	if calls != 1 {
		t.Fatalf("submit calls = %d, want 1", calls)
	}
	// After the answer lands, submitting works again.
	if cmd := a.submitAppViewCmd(); cmd == nil {
		t.Fatal("submit stayed refused after the answer landed")
	}
}

// A bare Space types a space into the field (bubbletea names the key
// "space", and TypeIntoEdit would reject the key name).
func TestAppViewSpaceTypes(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	view := appViewFixture()
	view.SubmitLabel = "Submit"
	view.Blocks = append(view.Blocks, blocks.InputBlock{BlockID: "f1", ActionID: "a1", ElementKind: "plain_text_input"})
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: view})
	a.Update(keyPress('i'))
	a.Update(keyCode(tea.KeySpace))
	a.Update(keyPress('w'))
	if got := a.appView.InputText(0); got != " w" {
		t.Fatalf("text = %q, want a leading space", got)
	}
}

// Pasting into the edited field inserts the text (single-line fields
// flatten newlines).
func TestAppViewPasteIntoEdit(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	view := appViewFixture()
	view.SubmitLabel = "Submit"
	view.Blocks = append(view.Blocks, blocks.InputBlock{BlockID: "f1", ActionID: "a1", ElementKind: "plain_text_input"})
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: view})
	a.Update(keyPress('i'))
	a.Update(tea.PasteMsg{Content: "he\nllo"})
	if got := a.appView.InputText(0); got != "he llo" {
		t.Fatalf("text = %q, want pasted text flattened", got)
	}
}

// The chooser cannot stay open across a submit: the answer replaces
// the dialog, and `b` is refused while the submit runs.
func TestAppViewSubmitClosesChooser(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 30))
	view := appViewFixture()
	view.SubmitLabel = "Submit"
	a.setAppViewServiceForTest(func(fns *core.AppViewServiceFuncs) {
		fns.Submit = func(teamID, viewID, serviceID string, values map[string]map[string]core.ViewSubmitValue) (*core.AppView, string, map[string]string, error) {
			return view, "push", nil, nil
		}
	})
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: view})

	// The user presses b (chooser) while the submit is in flight...
	_, enterCmd := a.Update(keyCode(tea.KeyEnter))
	if _, cmd := a.Update(keyPress('b')); cmd != nil {
		t.Fatal("b opened the chooser while a submit was in flight")
	}
	// ...and the answer installs without leaving a stale chooser.
	a.Update(drainCmd(enterCmd)[0])
	if a.mode != ModeAppView {
		t.Fatalf("mode = %v, want the pushed dialog", a.mode)
	}
}

// Tab into a field below the window scrolls it into view.
func TestAppViewTabScrollsFieldIntoView(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withSize(100, 12)) // tiny window
	view := appViewFixture()
	view.SubmitLabel = "Submit"
	view.Blocks = append(view.Blocks, blocks.InputBlock{BlockID: "f1", ActionID: "a1", ElementKind: "plain_text_input"})
	a.Update(AppViewOpenedMsg{TeamID: "T1", View: view})
	a.View() // record rows
	before := a.appView.Current() != nil
	a.Update(keyPress('i'))
	a.Update(keyCode(tea.KeyTab))
	plain := ansi.Strip(a.View().Content)
	if !before {
		t.Fatal("no dialog")
	}
	// The field's label must now be visible (the window snapped to it).
	if !strings.Contains(plain, "Input") {
		t.Fatalf("edited field scrolled out of view:\n%s", plain)
	}
}
