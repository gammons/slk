package ui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/slackurl"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/sidebar"
	"github.com/gammons/slk/internal/ui/wintree"
)

func linkTestApp(t *testing.T) (*App, *string) {
	t.Helper()
	// withSize(0, 0) preserves NewApp's unsized state: this fixture never
	// renders, and the original builder set no dimensions.
	app := newTestApp(t, withSize(0, 0), withActiveTeam("T1"))
	app.workspaceDomains["T1"] = "myteam"
	var opened string
	app.browserOpener = func(url string) tea.Cmd {
		opened = url
		return nil
	}
	app.setChannelLookupFuncForTest(func(channelID ids.ChannelID) (string, string, bool) {
		if channelID == "C054JFCBN69" {
			return "general", "channel", true
		}
		return "", "", false
	})
	return app, &opened
}

func drainCmd(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	var out []tea.Msg
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, c := range batch {
			out = append(out, drainCmd(c)...)
		}
		return out
	}
	if msg != nil {
		out = append(out, msg)
	}
	return out
}

func TestOpenLink_NonSlackURL_OpensBrowser(t *testing.T) {
	app, opened := linkTestApp(t)
	_, cmd := app.Update(OpenLinkMsg{URL: "https://github.com/foo/bar"})
	drainCmd(cmd)
	if *opened != "https://github.com/foo/bar" {
		t.Errorf("browser opened %q", *opened)
	}
}

func TestOpenLink_ForeignWorkspace_OpensBrowser(t *testing.T) {
	app, opened := linkTestApp(t)
	url := "https://otherteam.slack.com/archives/C054JFCBN69/p1779284733270139"
	_, cmd := app.Update(OpenLinkMsg{URL: url})
	drainCmd(cmd)
	if *opened != url {
		t.Errorf("browser opened %q, want %q", *opened, url)
	}
}

func TestOpenLink_ConfiguredPermalinkDomainAlias_NavigatesInApp(t *testing.T) {
	app, opened := linkTestApp(t)
	app.Update(WorkspaceReadyMsg{TeamID: "T1", PermalinkDomains: []string{"legacy"}})

	_, cmd := app.Update(OpenLinkMsg{URL: "https://legacy.slack.com/archives/C054JFCBN69/p1779284733270139"})
	msgs := drainCmd(cmd)
	if len(msgs) != 1 {
		t.Fatalf("got %#v, want one ChannelSelectedMsg", msgs)
	}
	if _, ok := msgs[0].(ChannelSelectedMsg); !ok {
		t.Fatalf("got %#v, want ChannelSelectedMsg", msgs[0])
	}
	if *opened != "" {
		t.Errorf("browser opened %q", *opened)
	}
	if !app.linkOpensInApp("https://legacy.slack.com/archives/C054JFCBN69/p1779284733270139") {
		t.Error("link picker would not mark alias link as in-app")
	}
}

// A permalink to a public channel the sidebar does not hold is joined
// first, the same as a clicked #channel mention, rather than opening a
// browser that cannot show the conversation.
func TestOpenLink_UnknownPublicChannel_Joins(t *testing.T) {
	app, opened := linkTestApp(t)
	var joined []string
	fns := channelFuncsForTest(app)
	fns.Join = func(_ ids.TeamID, id ids.ChannelID, name string) core.Msg {
		joined = append(joined, string(id))
		return ChannelJoinedMsg{ID: string(id), Name: name}
	}
	setChannelFuncsForTest(app, fns)

	url := "https://myteam.slack.com/archives/C0FAKE12345/p1779284733270139"
	_, cmd := app.Update(OpenLinkMsg{URL: url})
	drainCmd(cmd)
	if len(joined) != 1 || joined[0] != "C0FAKE12345" {
		t.Fatalf("joined = %v, want one join of C0FAKE12345", joined)
	}
	if app.pendingLinkNav == nil || string(app.pendingLinkNav.ChannelID) != "C0FAKE12345" {
		t.Errorf("pendingLinkNav = %+v, want the channel target kept for the load", app.pendingLinkNav)
	}
	if *opened != "" {
		t.Errorf("browser opened %q", *opened)
	}
	if !app.linkOpensInApp(url) {
		t.Error("link picker would not mark the joinable channel link as in-app")
	}
}

// A load for the channel the user is leaving can arrive after the link
// saved its join target. It must not cancel the navigation, or the
// joined channel opens without selecting the linked message.
func TestOpenLink_JoinSurvivesOldChannelLoad(t *testing.T) {
	app, _ := linkTestApp(t)
	app.activeChannelID = "C054JFCBN69"
	app.messagepane.SetMessages([]messages.MessageItem{{TS: "1700000000.000001", Text: "current"}})
	fns := channelFuncsForTest(app)
	fns.Join = func(_ ids.TeamID, id ids.ChannelID, name string) core.Msg {
		return ChannelJoinedMsg{ID: string(id), Name: name}
	}
	setChannelFuncsForTest(app, fns)

	url := "https://myteam.slack.com/archives/C0FAKE12345/p1779284733270139"
	_, cmd := app.Update(OpenLinkMsg{URL: url})
	drainCmd(cmd) // the join is dispatched and answers

	// The channel the user is leaving finishes loading.
	app.Update(MessagesLoadedMsg{
		ChannelID: "C054JFCBN69",
		Messages:  []messages.MessageItem{{TS: "1700000000.000001"}},
	})
	if app.pendingLinkNav == nil {
		t.Fatal("a load for the old channel cancelled the join's navigation target")
	}

	// The join lands and opens the joined channel; its history then
	// arrives with the linked message.
	_, joinCmd := app.Update(ChannelJoinedMsg{ID: "C0FAKE12345", Name: "random", TeamID: "T1"})
	for _, m := range drainCmd(joinCmd) {
		app.Update(m)
	}
	app.Update(MessagesLoadedMsg{
		ChannelID: "C0FAKE12345",
		Messages:  []messages.MessageItem{{TS: "1779284733.270139", Text: "linked"}},
	})
	sel, ok := app.messagepane.SelectedMessage()
	if !ok || sel.TS != "1779284733.270139" {
		t.Fatalf("selected = %+v, want the linked message", sel)
	}
}

// A join that answers after the user switched workspaces must not fold
// its channel into the sidebar now on screen or open it there.
func TestChannelJoined_WorkspaceLeft_Ignored(t *testing.T) {
	app, _ := linkTestApp(t)
	app.activeTeamID = "T2"
	before := len(app.sidebar.Items())
	_, cmd := app.Update(ChannelJoinedMsg{ID: "C0FAKE12345", Name: "random", TeamID: "T1"})
	for _, m := range drainCmd(cmd) {
		if cs, ok := m.(ChannelSelectedMsg); ok {
			t.Fatalf("a join from T1 opened its channel in T2: %+v", cs)
		}
	}
	if got := len(app.sidebar.Items()); got != before {
		t.Errorf("sidebar rows = %d, want %d", got, before)
	}
}

// A join that answers after the user opened a newer link may add its
// channel to the sidebar, but must not open it over the newer jump.
func TestChannelJoined_SupersededJumpDoesNotOpen(t *testing.T) {
	app, _ := linkTestApp(t)
	fns := channelFuncsForTest(app)
	fns.Join = func(_ ids.TeamID, id ids.ChannelID, name string) core.Msg {
		return ChannelJoinedMsg{ID: string(id), Name: name}
	}
	setChannelFuncsForTest(app, fns)

	_, joinCmd := app.Update(OpenLinkMsg{URL: "https://myteam.slack.com/archives/C0FAKEAAAA/p1779284733270139"})
	// A newer, known channel starts before the join answers.
	app.Update(OpenLinkMsg{URL: "https://myteam.slack.com/archives/C054JFCBN69/p1779284733270139"})

	var joined ChannelJoinedMsg
	for _, m := range drainCmd(joinCmd) {
		if cj, ok := m.(ChannelJoinedMsg); ok {
			joined = cj
		}
	}
	if joined.ID == "" {
		t.Fatal("the join command produced no ChannelJoinedMsg")
	}
	_, cmd := app.Update(joined)
	for _, m := range drainCmd(cmd) {
		if cs, ok := m.(ChannelSelectedMsg); ok {
			t.Fatalf("a superseded join opened %s over the newer jump", cs.ID)
		}
	}
	found := false
	for _, it := range app.sidebar.Items() {
		if it.ID == "C0FAKEAAAA" {
			found = true
		}
	}
	if !found {
		t.Error("a superseded join's channel is missing from the sidebar")
	}
	if app.pendingLinkNav == nil || string(app.pendingLinkNav.ChannelID) != "C054JFCBN69" {
		t.Fatalf("pendingLinkNav = %+v, want the newer jump kept", app.pendingLinkNav)
	}
}

// Picking a channel in the sidebar while an archive-link join is still
// in flight cancels the join: its result must not open the joined
// channel afterward.
func TestChannelJoined_SidebarPickCancelsJoin(t *testing.T) {
	app, _ := linkTestApp(t)
	fns := channelFuncsForTest(app)
	fns.Join = func(_ ids.TeamID, id ids.ChannelID, name string) core.Msg {
		return ChannelJoinedMsg{ID: string(id), Name: name}
	}
	setChannelFuncsForTest(app, fns)

	_, joinCmd := app.Update(OpenLinkMsg{URL: "https://myteam.slack.com/archives/C0FAKEAAAA/p1779284733270139"})
	var joined ChannelJoinedMsg
	for _, m := range drainCmd(joinCmd) {
		if cj, ok := m.(ChannelJoinedMsg); ok {
			joined = cj
		}
	}
	if joined.ID == "" {
		t.Fatal("the join command produced no ChannelJoinedMsg")
	}

	// The user picks a sidebar channel while the join is in flight.
	app.Update(ChannelSelectedMsg{ID: "C2", Name: "random", Type: "channel", TeamID: "T1"})

	_, cmd := app.Update(joined)
	for _, m := range drainCmd(cmd) {
		if cs, ok := m.(ChannelSelectedMsg); ok && cs.ID == "C0FAKEAAAA" {
			t.Fatalf("a join superseded by a sidebar pick opened its channel: %+v", cs)
		}
	}
}

// An older link's queued channel selection must not be mistaken for a
// fresh user pick and cancel a newer link's join.
func TestChannelSelected_OlderLinkSelectionDoesNotCancelNewerJoin(t *testing.T) {
	app, _ := linkTestApp(t)
	fns := channelFuncsForTest(app)
	fns.Join = func(_ ids.TeamID, id ids.ChannelID, name string) core.Msg {
		return ChannelJoinedMsg{ID: string(id), Name: name}
	}
	setChannelFuncsForTest(app, fns)
	app.activeChannelID = "COTHER"

	// An older link to a known channel queues its selection.
	_, olderCmd := app.Update(OpenLinkMsg{URL: "https://myteam.slack.com/archives/C054JFCBN69/p1779284733270139"})
	if olderCmd == nil {
		t.Fatal("the known-channel link produced no selection")
	}

	// A newer link to an unknown channel starts joining first.
	_, joinCmd := app.Update(OpenLinkMsg{URL: "https://myteam.slack.com/archives/C0FAKEAAAA/p1779284733270139"})
	if joinCmd == nil {
		t.Fatal("the unknown-channel link produced no join command")
	}

	// The older selection lands and must not cancel the newer join.
	for _, m := range drainCmd(olderCmd) {
		if cs, ok := m.(ChannelSelectedMsg); ok {
			app.Update(cs)
		}
	}
	if app.pendingLinkNav == nil || string(app.pendingLinkNav.ChannelID) != "C0FAKEAAAA" {
		t.Fatalf("pendingLinkNav = %+v, want the newer join's target", app.pendingLinkNav)
	}
	if app.joiningChannel != "C0FAKEAAAA" {
		t.Fatalf("joiningChannel = %q, want the newer join kept", app.joiningChannel)
	}

	// The newer join still opens its channel.
	var joined ChannelJoinedMsg
	for _, m := range drainCmd(joinCmd) {
		if cj, ok := m.(ChannelJoinedMsg); ok {
			joined = cj
		}
	}
	if joined.ID == "" {
		t.Fatal("the newer join produced no ChannelJoinedMsg")
	}
	_, cmd := app.Update(joined)
	found := false
	for _, m := range drainCmd(cmd) {
		if cs, ok := m.(ChannelSelectedMsg); ok && cs.ID == "C0FAKEAAAA" {
			found = true
		}
	}
	if !found {
		t.Error("the newer join did not open its channel after the older selection landed")
	}
}

// A cross-workspace permalink join that is refused must leave the
// destination workspace on a real conversation, not an empty pane.
func TestChannelJoinFailed_CrossWorkspaceRestoresChannel(t *testing.T) {
	oldTick := toastTick
	toastTick = func(time.Duration, func(time.Time) tea.Msg) tea.Cmd { return nil }
	t.Cleanup(func() { toastTick = oldTick })

	app, _ := linkTestApp(t)
	app.SetChannels([]sidebar.ChannelItem{{ID: "C0FAKEAAAA", Name: "random", Type: "channel"}})
	app.activeChannelID = ""
	app.pendingLinkNav = &pendingLinkNav{Location: Location{ChannelID: "C0NEWLINK"}}
	app.joiningChannel = "C0NEWLINK"

	_, cmd := app.Update(ChannelJoinFailedMsg{ID: "C0NEWLINK", Name: "secret", TeamID: "T1"})
	var selected *ChannelSelectedMsg
	for _, m := range drainCmd(cmd) {
		if cs, ok := m.(ChannelSelectedMsg); ok {
			selected = &cs
		}
	}
	if selected == nil || selected.ID != "C0FAKEAAAA" {
		t.Fatalf("failed join restored %+v, want the workspace's channel C0FAKEAAAA", selected)
	}
	if app.pendingLinkNav != nil || app.joiningChannel != "" {
		t.Errorf("pendingLinkNav=%+v joiningChannel=%q, want both cleared", app.pendingLinkNav, app.joiningChannel)
	}
}

// The fallback a failed join queues must not override a newer jump that
// starts before it lands.
func TestChannelJoinFailed_RestoreDroppedAfterNewerJump(t *testing.T) {
	oldTick := toastTick
	toastTick = func(time.Duration, func(time.Time) tea.Msg) tea.Cmd { return nil }
	t.Cleanup(func() { toastTick = oldTick })

	app, _ := linkTestApp(t)
	app.SetChannels([]sidebar.ChannelItem{{ID: "C0FAKEAAAA", Name: "random", Type: "channel"}})
	app.activeChannelID = ""
	app.linkSeq = 5
	app.pendingLinkNav = &pendingLinkNav{Location: Location{ChannelID: "C0NEWLINK"}}
	app.joiningChannel = "C0NEWLINK"

	_, cmd := app.Update(ChannelJoinFailedMsg{ID: "C0NEWLINK", Name: "secret", TeamID: "T1", LinkSeq: 5})
	var restore *ChannelSelectedMsg
	for _, m := range drainCmd(cmd) {
		if cs, ok := m.(ChannelSelectedMsg); ok {
			restore = &cs
		}
	}
	if restore == nil {
		t.Fatal("the failed join queued no fallback selection")
	}

	// A newer link jump starts before the fallback lands.
	app.Update(OpenLinkMsg{URL: "https://myteam.slack.com/archives/C054JFCBN69/p1779284733270139"})

	app.Update(*restore)
	if app.activeChannelID == "C0FAKEAAAA" {
		t.Fatal("a failed join's fallback opened over a newer jump")
	}
}

// A refused join ends the permalink navigation: a later load of that
// channel must not pick up the stale target.
func TestChannelJoinFailed_ClearsPendingLinkNav(t *testing.T) {
	app, _ := linkTestApp(t)
	app.pendingLinkNav = &pendingLinkNav{Location: Location{ChannelID: "C0FAKE12345"}}
	app.Update(ChannelJoinFailedMsg{ID: "C0FAKE12345", Name: "gone"})
	if app.pendingLinkNav != nil {
		t.Errorf("pendingLinkNav = %+v, want nil after a refused join", app.pendingLinkNav)
	}
}

// A channel the sidebar does not hold is no longer sent to a browser
// that cannot show it; it is joined instead. A link whose domain is
// another workspace still goes to the browser.
func TestOpenLink_UnknownChannel_IsNotBrowsed(t *testing.T) {
	app, opened := linkTestApp(t)
	url := "https://myteam.slack.com/archives/CUNKNOWN1/p1779284733270139"
	_, cmd := app.Update(OpenLinkMsg{URL: url})
	drainCmd(cmd)
	if *opened != "" {
		t.Errorf("browser opened %q; an unknown active-workspace channel must not leave slk", *opened)
	}
}

// A DM permalink can name a conversation the sidebar and cache do not
// know (a Grid-shared DM). Open it by ID rather than sending the user
// to a browser that cannot show it.
func TestOpenLink_UnknownDM_OpensByID(t *testing.T) {
	app, opened := linkTestApp(t)
	url := "https://myteam.slack.com/archives/D0FAKE12345/p1779284733270139"
	_, cmd := app.Update(OpenLinkMsg{URL: url})
	msgs := drainCmd(cmd)
	var sel *ChannelSelectedMsg
	for _, m := range msgs {
		if cs, ok := m.(ChannelSelectedMsg); ok {
			sel = &cs
		}
	}
	if sel == nil {
		t.Fatalf("no ChannelSelectedMsg in %#v", msgs)
	}
	if sel.ID != "D0FAKE12345" || sel.Name != "D0FAKE12345" || sel.Type != "dm" || sel.TeamID != "T1" {
		t.Errorf("ChannelSelectedMsg = %+v, want the ID as its fallback name", sel)
	}
	if *opened != "" {
		t.Errorf("browser opened %q", *opened)
	}
}

// A G ID can be a private channel, not only a group DM. The opener asks
// the server for the kind instead of labelling every unknown G a DM.
func TestOpenLink_UnknownGID_ResolvesPrivateChannel(t *testing.T) {
	app, opened := linkTestApp(t)
	app.setChannelInfoForTest(func(_ context.Context, _ ids.TeamID, channelID ids.ChannelID) (core.ChannelInfo, error) {
		if channelID != "G0FAKEPRIV" {
			return core.ChannelInfo{}, errors.New("not found")
		}
		return core.ChannelInfo{Type: "private"}, nil
	})
	url := "https://myteam.slack.com/archives/G0FAKEPRIV/p1779284733270139"
	_, cmd := app.Update(OpenLinkMsg{URL: url})
	msgs := drainCmd(cmd)
	var sel *ChannelSelectedMsg
	for _, m := range msgs {
		if cs, ok := m.(ChannelSelectedMsg); ok {
			sel = &cs
		}
	}
	if sel == nil {
		t.Fatalf("no ChannelSelectedMsg in %#v", msgs)
	}
	if sel.ID != "G0FAKEPRIV" || sel.Type != "private" || sel.TeamID != "T1" {
		t.Errorf("ChannelSelectedMsg = %+v, want the resolved private channel", sel)
	}
	if *opened != "" {
		t.Errorf("browser opened %q", *opened)
	}
}

// The conversation lookup for an unknown DM can answer after the user
// opened something else. Its result must not drag them back.
func TestOpenLink_StaleDMInfoDropped(t *testing.T) {
	app, _ := linkTestApp(t)
	app.setChannelInfoForTest(func(context.Context, ids.TeamID, ids.ChannelID) (core.ChannelInfo, error) {
		return core.ChannelInfo{Type: "dm"}, nil
	})
	app.activeChannelID = "CURRENT"

	_, cmd := app.Update(OpenLinkMsg{URL: "https://myteam.slack.com/archives/D0FAKEAAAA/p1779284733270139"})
	// A newer jump to another conversation starts before the lookup
	// answers; its target must survive the stale answer's completion.
	app.Update(OpenLinkMsg{URL: "https://myteam.slack.com/archives/D0FAKEBBBB/p1779284733270139"})

	var stale *ChannelSelectedMsg
	for _, m := range drainCmd(cmd) {
		if cs, ok := m.(ChannelSelectedMsg); ok {
			stale = &cs
		}
	}
	if stale == nil {
		t.Fatal("the conversation lookup produced no selection")
	}
	app.Update(*stale)
	if app.activeChannelID != "CURRENT" {
		t.Fatalf("stale lookup switched to %q", app.activeChannelID)
	}
	if app.pendingLinkNav == nil || string(app.pendingLinkNav.ChannelID) != "D0FAKEBBBB" {
		t.Fatalf("pendingLinkNav = %+v, want the newer target kept", app.pendingLinkNav)
	}
}

// The conversation lookup for an unknown DM runs while the previous
// channel may still load. That load clears the pending target; the
// lookup result carries the target itself and must re-arm it.
func TestOpenLink_DMTargetSurvivesInterveningLoad(t *testing.T) {
	app, _ := linkTestApp(t)
	app.setChannelInfoForTest(func(context.Context, ids.TeamID, ids.ChannelID) (core.ChannelInfo, error) {
		return core.ChannelInfo{Type: "dm"}, nil
	})
	app.activeChannelID = "CURRENT"
	app.messagepane.SetMessages([]messages.MessageItem{{TS: "1.0", Text: "current"}})

	_, cmd := app.Update(OpenLinkMsg{URL: "https://myteam.slack.com/archives/D0FAKE12345/p1779284733270139"})
	// The channel on screen finishes loading while the lookup runs.
	app.Update(MessagesLoadedMsg{
		ChannelID: "CURRENT",
		Messages:  []messages.MessageItem{{TS: "1.0"}},
	})
	if app.pendingLinkNav != nil {
		t.Fatal("precondition: the old channel's load should have cleared the target")
	}

	// The lookup answers, and its target is installed again.
	for _, m := range drainCmd(cmd) {
		app.Update(m)
	}
	if app.pendingLinkNav == nil ||
		string(app.pendingLinkNav.ChannelID) != "D0FAKE12345" ||
		string(app.pendingLinkNav.MessageTS) != "1779284733.270139" {
		t.Fatalf("pendingLinkNav = %+v, want the DM target re-armed", app.pendingLinkNav)
	}

	app.Update(MessagesLoadedMsg{
		ChannelID: "D0FAKE12345",
		Messages:  []messages.MessageItem{{TS: "1779284733.270139", Text: "linked"}},
	})
	sel, ok := app.messagepane.SelectedMessage()
	if !ok || sel.TS != "1779284733.270139" {
		t.Fatalf("selected = %+v, want the linked DM message", sel)
	}
}

// An upload only forbids in-app navigation, not opening a plain web
// link in the browser.
func TestOpenLink_BrowserLinkDuringUploadOpens(t *testing.T) {
	app, opened := linkTestApp(t)
	app.compose.SetUploading(true)
	defer app.compose.SetUploading(false)

	url := "https://example.com/page"
	app.Update(OpenLinkMsg{URL: url})
	if *opened != url {
		t.Fatalf("browser opened %q, want %q", *opened, url)
	}
	if got := statusbarText(app); strings.Contains(got, "Upload in progress") {
		t.Errorf("status bar = %q, want no upload toast for a browser link", got)
	}
}

func TestOpenLink_OtherChannel_DispatchesChannelSelected(t *testing.T) {
	app, opened := linkTestApp(t)
	app.activeChannelID = "CELSEWHERE"
	_, cmd := app.Update(OpenLinkMsg{URL: "https://myteam.slack.com/archives/C054JFCBN69/p1779284733270139"})
	msgs := drainCmd(cmd)
	var sel *ChannelSelectedMsg
	for _, m := range msgs {
		if cs, ok := m.(ChannelSelectedMsg); ok {
			sel = &cs
		}
	}
	if sel == nil {
		t.Fatalf("no ChannelSelectedMsg in %#v", msgs)
	}
	if sel.ID != "C054JFCBN69" || sel.Name != "general" || sel.Type != "channel" {
		t.Errorf("ChannelSelectedMsg = %+v", sel)
	}
	if app.pendingLinkNav == nil || string(app.pendingLinkNav.MessageTS) != "1779284733.270139" {
		t.Errorf("pendingLinkNav = %+v", app.pendingLinkNav)
	}
	if *opened != "" {
		t.Errorf("browser should not open, got %q", *opened)
	}
}

func TestOpenLink_ActiveChannel_SelectsMessage(t *testing.T) {
	app, opened := linkTestApp(t)
	app.activeChannelID = "C054JFCBN69"
	app.messagepane.SetMessages([]messages.MessageItem{
		{TS: "1779284733.270139", Text: "target"},
		{TS: "1779284734.000000", Text: "newer"},
	})
	_, cmd := app.Update(OpenLinkMsg{URL: "https://myteam.slack.com/archives/C054JFCBN69/p1779284733270139"})
	drainCmd(cmd)
	sel, ok := app.messagepane.SelectedMessage()
	if !ok || sel.TS != "1779284733.270139" {
		t.Errorf("selected = %+v ok=%v", sel, ok)
	}
	if app.pendingLinkNav != nil {
		t.Errorf("pendingLinkNav not cleared: %+v", app.pendingLinkNav)
	}
	if *opened != "" {
		t.Errorf("browser should not open for an in-app navigation, got %q", *opened)
	}
}

func TestOpenLink_ActiveChannel_TSNotLoaded_FetchesAround(t *testing.T) {
	app, _ := linkTestApp(t)
	var fetchedChannel, fetchedTS string
	setChannelFetchAroundForTest(app, func(channelID ids.ChannelID, ts ids.MessageTS) core.Msg {
		fetchedChannel, fetchedTS = string(channelID), string(ts)
		return nil
	})
	app.activeChannelID = "C054JFCBN69"
	app.messagepane.SetMessages([]messages.MessageItem{
		{TS: "1779284734.000000", Text: "only newer"},
	})
	_, cmd := app.Update(OpenLinkMsg{URL: "https://myteam.slack.com/archives/C054JFCBN69/p1779284733270139"})
	drainCmd(cmd)
	if fetchedChannel != "C054JFCBN69" || fetchedTS != "1779284733.270139" {
		t.Errorf("FetchAround not dispatched: ch=%q ts=%q", fetchedChannel, fetchedTS)
	}
	if app.pendingLinkNav != nil {
		t.Errorf("pendingLinkNav not cleared: %+v", app.pendingLinkNav)
	}
}

func TestOpenLink_ThreadPermalink_OpensThread(t *testing.T) {
	app, _ := linkTestApp(t)
	app.activeChannelID = "C054JFCBN69"
	var fetchedChannel, fetchedThread string
	app.setThreadFetcherForTest(func(channelID ids.ChannelID, threadTS ids.ThreadTS) core.Msg {
		fetchedChannel, fetchedThread = string(channelID), string(threadTS)
		return nil
	})
	_, cmd := app.Update(OpenLinkMsg{URL: "https://myteam.slack.com/archives/C054JFCBN69/p1779284733270139?thread_ts=1779284700.000100"})
	drainCmd(cmd)
	if !app.threadVisible {
		t.Fatal("thread panel not visible")
	}
	if got := app.threadPanel.ThreadTS(); got != "1779284700.000100" {
		t.Errorf("ThreadTS = %q", got)
	}
	if fetchedChannel != "C054JFCBN69" || fetchedThread != "1779284700.000100" {
		t.Errorf("fetch = (%q, %q)", fetchedChannel, fetchedThread)
	}
}

func TestOpenLink_ThreadPermalink_SelectsExactTarget(t *testing.T) {
	const parentTS = "1779284700.000100"
	const targetTS = "1779284733.270139"
	parent := messages.MessageItem{TS: parentTS, Text: "parent"}
	target := messages.MessageItem{TS: targetTS, Text: "older reply"}
	newer := messages.MessageItem{TS: "1779284734.000000", Text: "newer reply"}
	for _, tc := range []struct {
		name, permalinkTS, wantTS string
		cached                    []messages.MessageItem
	}{
		{"older reply", "1779284733270139", targetTS, nil},
		{"cache contains target", "1779284733270139", targetTS, []messages.MessageItem{parent, target, newer}},
		{"cache misses target", "1779284733270139", targetTS, []messages.MessageItem{parent, newer}},
		{"parent", "1779284700000100", parentTS, []messages.MessageItem{parent, target, newer}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, _ := linkTestApp(t)
			app.activeChannelID = "C054JFCBN69"
			app.SetThreadService(core.NewThreadService(core.ThreadServiceFuncs{
				CacheRead: func(ids.ChannelID, ids.ThreadTS) []messages.MessageItem { return tc.cached },
				Fetch: func(ids.ChannelID, ids.ThreadTS) core.Msg {
					return ThreadRepliesLoadedMsg{ThreadTS: parentTS, Replies: []messages.MessageItem{target, newer}}
				},
			}))
			_, cmd := app.Update(OpenLinkMsg{URL: "https://myteam.slack.com/archives/C054JFCBN69/p" + tc.permalinkTS + "?thread_ts=" + parentTS})
			loads := drainCmd(cmd)
			for i, m := range loads {
				app.Update(m)
				if i == len(loads)-1 || tc.name == "cache contains target" || tc.name == "parent" {
					if sel := app.threadPanel.SelectedReply(); sel == nil || sel.TS != tc.wantTS {
						t.Fatalf("load %d selected %+v, want %s", i, sel, tc.wantTS)
					}
				}
				if i < len(loads)-1 && app.pendingLinkNav == nil {
					t.Fatal("cached load cleared target before authoritative reload")
				}
			}
			if app.pendingLinkNav != nil {
				t.Fatal("authoritative load did not clear pending navigation")
			}
			// A subsequent ordinary refresh must not retain permalink targeting.
			app.Update(ThreadRepliesLoadedMsg{ThreadTS: parentTS, Replies: []messages.MessageItem{target, newer}})
			if sel := app.threadPanel.SelectedReply(); sel == nil || sel.TS != newer.TS {
				t.Fatalf("ordinary reload selected %+v, want newest", sel)
			}
		})
	}
}

func TestOpenLink_ThreadPermalink_RejectsStaleLoads(t *testing.T) {
	const parentTS = "1779284700.000100"
	target := messages.MessageItem{TS: "1779284733.270139", Text: "target"}
	newer := messages.MessageItem{TS: "1779284734.000000", Text: "keep"}
	for _, scenario := range []string{"other thread", "other channel", "other team", "closed", "new permalink"} {
		t.Run(scenario, func(t *testing.T) {
			app, _ := linkTestApp(t)
			app.activeChannelID = "C054JFCBN69"
			app.setThreadFetcherForTest(func(ids.ChannelID, ids.ThreadTS) core.Msg {
				return ThreadRepliesLoadedMsg{ThreadTS: parentTS, Replies: []messages.MessageItem{target, newer}}
			})
			_, cmd := app.Update(OpenLinkMsg{URL: "https://myteam.slack.com/archives/C054JFCBN69/p1779284733270139?thread_ts=" + parentTS})
			loads := drainCmd(cmd)
			channelID, threadTS := app.activeChannelID, parentTS
			switch scenario {
			case "other thread":
				threadTS = "1779284600.000100"
			case "other channel":
				channelID = "COTHER"
				app.activeChannelID = channelID
			case "other team":
				app.activeTeamID = "T2"
			case "closed":
				app.CloseThread()
			case "new permalink":
				app.Update(OpenLinkMsg{URL: "https://myteam.slack.com/archives/C054JFCBN69/p1779284734000000?thread_ts=" + parentTS})
			}
			app.threadPanel.SetThread(messages.MessageItem{TS: threadTS}, []messages.MessageItem{newer}, channelID, threadTS)
			pending := app.pendingLinkNav
			for _, m := range loads {
				app.Update(m)
			}
			if got := app.threadPanel.Replies(); len(got) != 1 || got[0].TS != newer.TS {
				t.Fatalf("stale load replaced replies: %+v", got)
			}
			if scenario == "new permalink" {
				if app.pendingLinkNav != pending {
					t.Fatal("stale load cleared newer navigation")
				}
			} else if app.pendingLinkNav != nil {
				t.Fatal("stale navigation not cleared")
			}
		})
	}
}

func TestOpenLink_ThreadPermalink_LoadOrderingAndCompletion(t *testing.T) {
	const parentTS = "1779284700.000100"
	target := messages.MessageItem{TS: "1779284733.270139", Text: "target"}
	newer := messages.MessageItem{TS: "1779284734.000000", Text: "newer"}
	for _, scenario := range []string{"fetch before cache", "nil fetch", "failed fetch", "failure before cache", "missing target", "empty thread"} {
		t.Run(scenario, func(t *testing.T) {
			app, _ := linkTestApp(t)
			app.activeChannelID = "C054JFCBN69"
			app.SetThreadService(core.NewThreadService(core.ThreadServiceFuncs{
				CacheRead: func(ids.ChannelID, ids.ThreadTS) []messages.MessageItem {
					return []messages.MessageItem{{TS: parentTS, Text: "parent"}, target, newer}
				},
				Fetch: func(ids.ChannelID, ids.ThreadTS) core.Msg {
					switch scenario {
					case "nil fetch":
						return nil
					case "failed fetch", "failure before cache":
						return ThreadRepliesLoadedMsg{ThreadTS: parentTS}
					case "missing target":
						return ThreadRepliesLoadedMsg{ThreadTS: parentTS, Replies: []messages.MessageItem{newer}}
					case "empty thread":
						return ThreadRepliesLoadedMsg{ThreadTS: parentTS, Replies: []messages.MessageItem{}}
					}
					return ThreadRepliesLoadedMsg{ThreadTS: parentTS, Replies: []messages.MessageItem{target}}
				},
			}))
			_, cmd := app.Update(OpenLinkMsg{URL: "https://myteam.slack.com/archives/C054JFCBN69/p1779284733270139?thread_ts=" + parentTS})
			loads := drainCmd(cmd)
			if len(loads) != 2 {
				t.Fatalf("got %d loads, want cache + fetch", len(loads))
			}
			if cmd := app.completePendingLinkNav(app.activeChannelID, true); cmd != nil {
				t.Fatal("channel reload reopened the pending thread")
			}
			if scenario == "fetch before cache" || scenario == "failure before cache" {
				loads[0], loads[1] = loads[1], loads[0]
			}
			for _, m := range loads {
				app.Update(m)
			}
			wantTS := target.TS
			if scenario == "missing target" {
				wantTS = newer.TS
			} else if scenario == "empty thread" {
				wantTS = parentTS
			}
			if sel := app.threadPanel.SelectedReply(); sel == nil || sel.TS != wantTS {
				t.Fatalf("selected %+v, want %s", sel, wantTS)
			}
			if scenario == "fetch before cache" && len(app.threadPanel.Replies()) != 1 {
				t.Fatal("late cache overwrote authoritative replies")
			}
			if app.pendingLinkNav != nil {
				t.Fatal("completed load left pending target armed")
			}
		})
	}
}

func TestOpenLink_ThreadPermalink_DoesNotTargetOrdinaryLoads(t *testing.T) {
	app, _ := linkTestApp(t)
	app.activeChannelID = "C054JFCBN69"
	const parentTS = "1779284700.000100"
	replies := []messages.MessageItem{{TS: "1779284733.270139"}, {TS: "1779284734.000000"}}
	app.setThreadFetcherForTest(func(ids.ChannelID, ids.ThreadTS) core.Msg {
		return ThreadRepliesLoadedMsg{ThreadTS: parentTS, Replies: replies}
	})
	app.Update(OpenLinkMsg{URL: "https://myteam.slack.com/archives/C054JFCBN69/p1779284733270139?thread_ts=" + parentTS})
	// An untagged refresh during the navigation cannot apply its target.
	app.Update(ThreadRepliesLoadedMsg{ThreadTS: parentTS, Replies: replies})
	if sel := app.threadPanel.SelectedReply(); sel == nil || sel.TS != replies[1].TS {
		t.Fatalf("ordinary refresh selected %+v, want newest", sel)
	}
	app.pendingLinkNav = nil
	cmd := app.openThreadPanel(messages.MessageItem{TS: parentTS}, app.activeChannelID, parentTS)
	for _, m := range drainCmd(cmd) {
		app.Update(m)
	}
	if sel := app.threadPanel.SelectedReply(); sel == nil || sel.TS != replies[1].TS {
		t.Fatalf("ordinary thread open selected %+v, want newest", sel)
	}
}

func TestOpenLink_ActiveChannel_RevealsSource(t *testing.T) {
	for _, fromThreads := range []bool{false, true} {
		app, _ := linkTestApp(t)
		app.activeChannelID = "C054JFCBN69"
		app.focusedPanel = PanelThread
		app.threadVisible = true
		if fromThreads {
			app.view = ViewThreads
			app.sidebar.SetThreadsActive()
		}
		app.messagepane.SetMessages([]messages.MessageItem{{TS: "1779284733.270139", Text: "source"}})
		app.Update(OpenLinkMsg{URL: "https://myteam.slack.com/archives/C054JFCBN69/p1779284733270139"})
		if app.view != ViewChannels || app.focusedPanel != PanelMessages {
			t.Fatalf("fromThreads=%v: view=%v focus=%v", fromThreads, app.view, app.focusedPanel)
		}
	}
}

func TestOpenLink_ActiveChannel_FromActivity_UnmarksActivity(t *testing.T) {
	app, _ := linkTestApp(t)
	app.activeChannelID = "C054JFCBN69"
	app.view = ViewActivity
	app.sidebar.SetActivityActive()
	app.messagepane.SetMessages([]messages.MessageItem{{TS: "1779284733.270139", Text: "source"}})

	app.Update(OpenLinkMsg{URL: "https://myteam.slack.com/archives/C054JFCBN69/p1779284733270139"})

	for _, line := range strings.Split(ansi.Strip(app.sidebar.View(20, 30)), "\n") {
		if strings.Contains(line, "Activity") && strings.Contains(line, "▌") {
			t.Fatalf("Activity row still marked after jumping back to the channel: %q", line)
		}
	}
}

func TestMessagesLoaded_CompletesPendingNav(t *testing.T) {
	app, _ := linkTestApp(t)
	app.activeChannelID = "C054JFCBN69"
	app.pendingLinkNav = &pendingLinkNav{Location: Location{
		ChannelID: ids.ChannelID("C054JFCBN69"),
		MessageTS: ids.MessageTS("1779284733.270139"),
	}}
	_, cmd := app.Update(MessagesLoadedMsg{
		ChannelID: "C054JFCBN69",
		Messages: []messages.MessageItem{
			{TS: "1779284733.270139", Text: "target"},
			{TS: "1779284734.000000", Text: "newer"},
		},
	})
	drainCmd(cmd)
	sel, ok := app.messagepane.SelectedMessage()
	if !ok || sel.TS != "1779284733.270139" {
		t.Errorf("selected = %+v ok=%v", sel, ok)
	}
	if app.pendingLinkNav != nil {
		t.Errorf("pendingLinkNav not cleared: %+v", app.pendingLinkNav)
	}
}

func TestOpenLink_OtherChannel_FreshCacheMissingTS_FetchesAround(t *testing.T) {
	app, _ := linkTestApp(t)
	app.activeChannelID = "CELSEWHERE"
	// Wire C054JFCBN69 as a tier-1 "fresh" channel (synced just now, so
	// reduceChannelSelected renders cache and fires NO fetch) whose
	// cached buffer does NOT contain the permalink's target ts.
	app.setChannelCacheReaderForTest(func(channelID ids.ChannelID) []messages.MessageItem {
		if channelID == "C054JFCBN69" {
			return []messages.MessageItem{{TS: "1779284734.000000", Text: "newer only"}}
		}
		return nil
	})
	app.setChannelSyncedAtReaderForTest(func(channelID ids.ChannelID) int64 {
		return time.Now().Unix()
	})
	var fetchedChannel, fetchedTS string
	setChannelFetchAroundForTest(app, func(channelID ids.ChannelID, ts ids.MessageTS) core.Msg {
		fetchedChannel, fetchedTS = string(channelID), string(ts)
		return nil
	})

	_, cmd := app.Update(OpenLinkMsg{URL: "https://myteam.slack.com/archives/C054JFCBN69/p1779284733270139"})
	// routeLink dispatched a ChannelSelectedMsg; feed it back through Update
	// (as the real program loop would) so the tier-1 fresh-cache path
	// completes the pending nav authoritatively.
	for _, m := range drainCmd(cmd) {
		if cs, ok := m.(ChannelSelectedMsg); ok {
			_, c2 := app.Update(cs)
			drainCmd(c2)
		}
	}
	if fetchedChannel != "C054JFCBN69" || fetchedTS != "1779284733.270139" {
		t.Errorf("FetchAround not dispatched on tier-1 fresh path: ch=%q ts=%q", fetchedChannel, fetchedTS)
	}
	if app.pendingLinkNav != nil {
		t.Errorf("pendingLinkNav leaked on tier-1 fresh path: %+v", app.pendingLinkNav)
	}
}

func TestChannelSelected_DifferentChannel_DropsPendingNav(t *testing.T) {
	app, _ := linkTestApp(t)
	app.pendingLinkNav = &pendingLinkNav{Location: Location{
		ChannelID: ids.ChannelID("C054JFCBN69"),
		MessageTS: ids.MessageTS("1.0"),
	}}
	_, cmd := app.Update(ChannelSelectedMsg{ID: "COTHER", Name: "other", Type: "channel"})
	drainCmd(cmd)
	if app.pendingLinkNav != nil {
		t.Errorf("pendingLinkNav should be dropped on unrelated navigation: %+v", app.pendingLinkNav)
	}
}

func TestMessagesAroundLoaded_ReplacesBufferAndSelects(t *testing.T) {
	app := NewApp()
	app.activeChannelID = "C1"
	app.Update(MessagesAroundLoadedMsg{
		ChannelID: "C1",
		TargetTS:  "1700000004.000000",
		Messages: []messages.MessageItem{
			{TS: "1700000003.000000", Text: "a"},
			{TS: "1700000004.000000", Text: "b"},
			{TS: "1700000005.000000", Text: "c"},
		},
	})
	sel, ok := app.messagepane.SelectedMessage()
	if !ok || sel.TS != "1700000004.000000" {
		t.Fatalf("selected %v ok=%v, want target ts", sel.TS, ok)
	}
}

// A failed jump must be non-destructive: if the fetched window doesn't
// contain the target, the current buffer (and position) stays intact —
// per the spec's error table — and the user just gets a toast.
func TestMessagesAroundLoaded_TargetMissingKeepsBuffer(t *testing.T) {
	app := NewApp()
	app.activeChannelID = "C1"
	app.messagepane.SetMessages([]messages.MessageItem{{TS: "1.0", Text: "keep"}})
	_, cmd := app.Update(MessagesAroundLoadedMsg{
		ChannelID: "C1",
		TargetTS:  "9.0",
		Messages:  []messages.MessageItem{{TS: "2.0", Text: "window"}},
	})
	sel, ok := app.messagepane.SelectedMessage()
	if !ok || sel.Text != "keep" {
		t.Fatalf("buffer replaced on failed jump: sel=%+v ok=%v", sel, ok)
	}
	var toast string
	for _, m := range drainCmd(cmd) {
		if tm, ok := m.(ToastMsg); ok {
			toast = tm.Text
		}
	}
	if toast != "Message not found in loaded history" {
		t.Fatalf("toast = %q", toast)
	}
}

func TestMessagesAroundLoaded_ErrorToasts(t *testing.T) {
	app := NewApp()
	app.activeChannelID = "C1"
	_, cmd := app.Update(MessagesAroundLoadedMsg{ChannelID: "C1", TargetTS: "1", Err: errors.New("boom")})
	msgs := drainCmd(cmd)
	found := false
	for _, m := range msgs {
		if _, ok := m.(ToastMsg); ok {
			found = true
		}
	}
	if !found {
		t.Fatal("expected ToastMsg on fetch failure")
	}
}

func TestMessagesAroundLoaded_StaleChannelDropped(t *testing.T) {
	app := NewApp()
	app.activeChannelID = "C2"
	app.messagepane.SetMessages([]messages.MessageItem{{TS: "1.0", Text: "keep"}})
	app.Update(MessagesAroundLoadedMsg{
		ChannelID: "C1",
		TargetTS:  "2.0",
		Messages:  []messages.MessageItem{{TS: "2.0", Text: "stale"}},
	})
	sel, _ := app.messagepane.SelectedMessage()
	if sel.Text != "keep" {
		t.Fatal("stale MessagesAroundLoadedMsg replaced active channel buffer")
	}
}

// Permalink upgrade: target outside the buffer now triggers FetchAround
// instead of the "older than loaded history" toast.
func TestCompletePendingNav_OffBufferTriggersFetchAround(t *testing.T) {
	app, _ := linkTestApp(t)
	var fetchedChannel, fetchedTS string
	setChannelFetchAroundForTest(app, func(channelID ids.ChannelID, ts ids.MessageTS) core.Msg {
		fetchedChannel, fetchedTS = string(channelID), string(ts)
		return nil
	})
	app.activeChannelID = "C054JFCBN69"
	app.pendingLinkNav = &pendingLinkNav{Location: Location{
		ChannelID: ids.ChannelID("C054JFCBN69"),
		MessageTS: ids.MessageTS("1700000001.000000"),
	}}

	_, cmd := app.Update(MessagesLoadedMsg{ChannelID: "C054JFCBN69", Messages: []messages.MessageItem{{TS: "1700000099.000000"}}})
	drainCmd(cmd)

	if fetchedChannel != "C054JFCBN69" || fetchedTS != "1700000001.000000" {
		t.Fatalf("FetchAround not dispatched: ch=%q ts=%q", fetchedChannel, fetchedTS)
	}
	if app.pendingLinkNav != nil {
		t.Fatal("pendingLinkNav not cleared")
	}
}

// A permalink can name a thread reply without ?thread_ts=, but channel
// history never contains replies. The cached thread parent opens the
// thread instead of reporting the message missing.
func TestMessagesAroundLoaded_LinkJumpToReplyOpensThread(t *testing.T) {
	app, _ := linkTestApp(t)
	app.activeChannelID = "C0FAKE12345"
	app.permalinkAroundChannel = "C0FAKE12345"
	app.permalinkAroundTS = "1795758938.692249"
	_, cmd := app.Update(MessagesAroundLoadedMsg{
		ChannelID: "C0FAKE12345",
		TargetTS:  "1795758938.692249",
		ThreadTS:  "1795720872.104439",
		Messages:  []messages.MessageItem{{TS: "1795758877.710699", Text: "adjacent"}},
	})
	drainCmd(cmd)
	if !app.threadVisible || app.threadPanel.ThreadTS() != "1795720872.104439" {
		t.Fatalf("threadVisible=%v threadTS=%q, want the reply's thread open",
			app.threadVisible, app.threadPanel.ThreadTS())
	}
	if app.permalinkAroundChannel != "" || app.permalinkAroundTS != "" {
		t.Errorf("permalinkAround marker = %q/%q, want cleared", app.permalinkAroundChannel, app.permalinkAroundTS)
	}
}

// A `/` jump is not a permalink jump. While a permalink fetch is
// pending it must still replace that pending marker, or its result is
// dropped as a replaced permalink fetch and the match never opens.
func TestMessagesAroundLoaded_SearchJumpAfterPermalinkApplies(t *testing.T) {
	app, _ := linkTestApp(t)
	app.activeChannelID = "C0FAKE12345"
	app.messagepane.SetMessages([]messages.MessageItem{{TS: "1.0", Text: "old"}})
	app.search = &activeSearch{query: "needle", matches: []string{"9.0"}, idx: 0}
	app.permalinkAroundChannel = "C0FAKE12345"
	app.permalinkAroundTS = "5.0"
	setChannelFetchAroundForTest(app, func(ids.ChannelID, ids.MessageTS) core.Msg { return nil })

	if cmd := app.jumpToCurrentMatch(); cmd != nil {
		_ = cmd()
	}
	if app.permalinkAroundChannel != "" || app.permalinkAroundTS != "" {
		t.Fatalf("search jump left the permalink marker %q/%q", app.permalinkAroundChannel, app.permalinkAroundTS)
	}

	app.Update(MessagesAroundLoadedMsg{
		ChannelID: "C0FAKE12345",
		TargetTS:  "9.0",
		Messages:  []messages.MessageItem{{TS: "9.0", Text: "match"}},
	})
	sel, ok := app.messagepane.SelectedMessage()
	if !ok || sel.TS != "9.0" {
		t.Fatalf("selected = %+v, want the search match", sel)
	}
}

// While a newer jump is still resolving it has no around-fetch marker
// yet; a late result for the jump it replaced must not touch the pane.
func TestMessagesAroundLoaded_StaleFetchWhileJumpPendingDropped(t *testing.T) {
	app, _ := linkTestApp(t)
	app.activeChannelID = "C0FAKE12345"
	app.messagepane.SetMessages([]messages.MessageItem{{TS: "1.0", Text: "kept"}})
	app.pendingLinkNav = &pendingLinkNav{Location: Location{
		ChannelID: "C0FAKE12345",
		MessageTS: "1795759999.000000",
	}}

	_, cmd := app.Update(MessagesAroundLoadedMsg{
		ChannelID: "C0FAKE12345",
		TargetTS:  "1795758938.692249",
		ThreadTS:  "1795720872.104439",
		Messages:  []messages.MessageItem{{TS: "1795758877.710699", Text: "jump A window"}},
	})
	drainCmd(cmd)

	if app.threadVisible {
		t.Fatalf("a replaced jump opened thread %q", app.threadPanel.ThreadTS())
	}
	sel, _ := app.messagepane.SelectedMessage()
	if sel.Text != "kept" {
		t.Fatalf("a replaced jump's result replaced the pane buffer with %q", sel.Text)
	}
	if app.pendingLinkNav == nil || string(app.pendingLinkNav.MessageTS) != "1795759999.000000" {
		t.Fatalf("pendingLinkNav = %+v, want the newer target kept", app.pendingLinkNav)
	}
}

// A `/` jump to an already-loaded match must cancel a cached-reply
// permalink fetch still in flight: its late result must not open the
// old reply's thread or move the selection.
func TestSearchJumpCancelsPendingReplyFetch(t *testing.T) {
	app, _ := linkTestApp(t)
	app.activeChannelID = "C0FAKE12345"
	app.messagepane.SetMessages([]messages.MessageItem{
		{TS: "9.0", Text: "match"},
		{TS: "1.0", Text: "old"},
	})
	app.search = &activeSearch{query: "needle", matches: []string{"9.0"}, idx: 0}
	app.permalinkAroundChannel = "C0FAKE12345"
	app.permalinkAroundTS = "5.0"
	app.aroundSeq = 7

	if cmd := app.jumpToCurrentMatch(); cmd != nil {
		t.Fatal("an already-loaded match returned a fetch command")
	}

	// The old reply fetch answers late with its original sequence.
	app.Update(MessagesAroundLoadedMsg{
		ChannelID: "C0FAKE12345",
		TargetTS:  "5.0",
		ThreadTS:  "4.0",
		Seq:       7,
		Messages:  []messages.MessageItem{{TS: "1.0", Text: "old"}},
	})
	if app.threadVisible {
		t.Fatalf("cancelled reply fetch opened thread %q", app.threadPanel.ThreadTS())
	}
	sel, _ := app.messagepane.SelectedMessage()
	if sel.TS != "9.0" {
		t.Fatalf("selected = %q, want the search match", sel.TS)
	}
}

// Opening another thread while a reply permalink's around-fetch runs
// cancels that fetch: its late result must not replace the newer thread.
func TestThreadOpenCancelsPendingReplyFetch(t *testing.T) {
	app, _ := linkTestApp(t)
	app.activeChannelID = "C0FAKE12345"
	app.setThreadFetcherForTest(func(ids.ChannelID, ids.ThreadTS) core.Msg { return nil })
	app.permalinkAroundChannel = "C0FAKE12345"
	app.permalinkAroundTS = "5.0"
	app.aroundSeq = 7

	app.openThreadPanel(messages.MessageItem{TS: "2.0", ThreadTS: "2.0", ReplyCount: 1, Text: "newer"}, "C0FAKE12345", "2.0")
	if got := app.threadPanel.ThreadTS(); got != "2.0" {
		t.Fatalf("thread TS = %q, want the user-opened thread 2.0", got)
	}

	// The old reply fetch answers with its original sequence.
	app.Update(MessagesAroundLoadedMsg{
		ChannelID: "C0FAKE12345",
		TargetTS:  "5.0",
		ThreadTS:  "4.0",
		Seq:       7,
		Messages:  []messages.MessageItem{{TS: "1.0", Text: "old"}},
	})
	if got := app.threadPanel.ThreadTS(); got != "2.0" {
		t.Fatalf("cancelled reply fetch replaced the newer thread with %q", got)
	}
}

// Leaving and returning to the channel while a reply permalink fetch
// runs cancels that fetch: its late result must not open the old reply
// and take focus from the user's new position.
func TestChannelSelectionCancelsPendingReplyFetch(t *testing.T) {
	app, _ := linkTestApp(t)
	app.activeChannelID = "C0FAKE12345"
	app.permalinkAroundChannel = "C0FAKE12345"
	app.permalinkAroundTS = "5.0"
	app.aroundSeq = 7

	app.Update(ChannelSelectedMsg{ID: "C2", Name: "other", Type: "channel", TeamID: "T1"})
	app.Update(ChannelSelectedMsg{ID: "C0FAKE12345", Name: "general", Type: "channel", TeamID: "T1"})

	app.Update(MessagesAroundLoadedMsg{
		ChannelID: "C0FAKE12345",
		TargetTS:  "5.0",
		ThreadTS:  "4.0",
		Seq:       7,
		Messages:  []messages.MessageItem{{TS: "1.0", Text: "old"}},
	})
	if app.threadVisible {
		t.Fatalf("an old jump opened thread %q after the user changed channels", app.threadPanel.ThreadTS())
	}
}

// Focusing another split window, even one showing the same channel,
// swaps the pane an in-flight reply fetch would write. The late result
// must not open the old reply's thread over the newly focused window.
func TestFocusWindowCancelsPendingReplyFetch(t *testing.T) {
	app, _ := linkTestApp(t)
	app.width, app.height = 200, 50
	app.Update(ChannelSelectedMsg{ID: "C0FAKE12345", Name: "general", Type: "channel", TeamID: "T1"})
	first := app.focusedWin
	if cmd := app.splitWindow(wintree.SplitSideBySide); cmd != nil {
		t.Fatal("split failed")
	}
	app.permalinkAroundChannel = "C0FAKE12345"
	app.permalinkAroundTS = "5.0"
	app.aroundSeq = 7

	app.focusWindow(first)

	app.Update(MessagesAroundLoadedMsg{
		ChannelID: "C0FAKE12345",
		TargetTS:  "5.0",
		ThreadTS:  "4.0",
		Seq:       7,
		Messages:  []messages.MessageItem{{TS: "1.0", Text: "old"}},
	})
	if app.threadVisible {
		t.Fatalf("an old jump opened thread %q after the user focused another window", app.threadPanel.ThreadTS())
	}
}

// Splitting focuses a new pane on the same channel. A reply fetch still
// in flight must not open its thread in that new pane.
func TestSplitWindowCancelsPendingReplyFetch(t *testing.T) {
	app, _ := linkTestApp(t)
	app.width, app.height = 200, 50
	app.Update(ChannelSelectedMsg{ID: "C0FAKE12345", Name: "general", Type: "channel", TeamID: "T1"})
	app.permalinkAroundChannel = "C0FAKE12345"
	app.permalinkAroundTS = "5.0"
	app.aroundSeq = 7

	if cmd := app.splitWindow(wintree.SplitSideBySide); cmd != nil {
		t.Fatal("split failed")
	}

	app.Update(MessagesAroundLoadedMsg{
		ChannelID: "C0FAKE12345",
		TargetTS:  "5.0",
		ThreadTS:  "4.0",
		Seq:       7,
		Messages:  []messages.MessageItem{{TS: "1.0", Text: "old"}},
	})
	if app.threadVisible {
		t.Fatalf("an old jump opened thread %q in the new window", app.threadPanel.ThreadTS())
	}
}

// Two reply jumps in one channel: a late result for the first must not
// replace the second's window or open the first target's thread.
func TestMessagesAroundLoaded_ReplacedJumpDropped(t *testing.T) {
	app, _ := linkTestApp(t)
	app.activeChannelID = "C0FAKE12345"
	app.messagepane.SetMessages([]messages.MessageItem{{TS: "1779284700.000100", Text: "kept"}})
	// The newer jump is the one waiting.
	app.permalinkAroundChannel = "C0FAKE12345"
	app.permalinkAroundTS = "1795759999.000000"

	// The replaced jump's result arrives late.
	_, cmd := app.Update(MessagesAroundLoadedMsg{
		ChannelID: "C0FAKE12345",
		TargetTS:  "1795758938.692249",
		ThreadTS:  "1795720872.104439",
		Messages:  []messages.MessageItem{{TS: "1795758877.710699", Text: "jump A window"}},
	})
	drainCmd(cmd)

	if app.threadVisible {
		t.Fatalf("late result for a replaced jump opened thread %q", app.threadPanel.ThreadTS())
	}
	sel, _ := app.messagepane.SelectedMessage()
	if sel.Text != "kept" {
		t.Fatalf("replaced jump replaced the pane buffer with %q", sel.Text)
	}
	if app.permalinkAroundChannel != "C0FAKE12345" || app.permalinkAroundTS != "1795759999.000000" {
		t.Fatalf("pending jump = %q/%q, want the newer target", app.permalinkAroundChannel, app.permalinkAroundTS)
	}
}

// The grid's org domain also names conversations the member workspace
// cannot see, such as an org-owned DM. Those must still switch to the
// org workspace, which can open them, instead of failing in the member.
func TestTeamForPermalink_GridOrgDomain_OrgOnlyChannelSwitchesToOrg(t *testing.T) {
	app, _ := linkTestApp(t)
	app.Update(WorkspaceReadyMsg{TeamID: "T1", EnterpriseID: "E1", GridMember: true})
	app.Update(WorkspaceReadyMsg{TeamID: "TORG", Domain: "grid.enterprise", EnterpriseID: "E1"})
	pl := slackurl.Permalink{Subdomain: "grid.enterprise", ChannelID: "DORGONLY"}
	if got, ok := app.teamForPermalink(pl); !ok || got != "TORG" {
		t.Fatalf("teamForPermalink = %q, %v; want the org workspace TORG for a channel the member does not know", got, ok)
	}
}

// On an Enterprise Grid every workspace's links carry the org's domain,
// so a link clicked in a member workspace names a domain that belongs to
// the org workspace. The channel lives in the member workspace the user
// is reading, so the click must stay there instead of switching to the
// org (where the channel is unknown) or opening a browser.
func TestOpenLink_GridOrgDomain_StaysInMemberWorkspace(t *testing.T) {
	app, opened := linkTestApp(t)
	app.Update(WorkspaceReadyMsg{TeamID: "T1", EnterpriseID: "E1", GridMember: true})
	app.Update(WorkspaceReadyMsg{TeamID: "TORG", Domain: "grid.enterprise", EnterpriseID: "E1"})
	if got, ok := app.teamForPermalink(slackurl.Permalink{Subdomain: "grid.enterprise", ChannelID: "C054JFCBN69"}); !ok || got != "T1" {
		t.Fatalf("teamForPermalink = %q, %v; want the active member workspace T1", got, ok)
	}

	url := "https://grid.enterprise.slack.com/archives/C054JFCBN69/p1779284733270139"
	_, cmd := app.Update(OpenLinkMsg{URL: url})
	msgs := drainCmd(cmd)
	var sel *ChannelSelectedMsg
	for _, m := range msgs {
		if cs, ok := m.(ChannelSelectedMsg); ok {
			sel = &cs
		}
	}
	if sel == nil {
		t.Fatalf("no ChannelSelectedMsg in %#v", msgs)
	}
	if sel.ID != "C054JFCBN69" || sel.TeamID != "T1" {
		t.Errorf("ChannelSelectedMsg = %+v, want the channel in the active workspace", sel)
	}
	if *opened != "" {
		t.Errorf("browser opened %q", *opened)
	}
}

// Opening a thread while an archive-link join is in flight cancels that
// join: its result must not replace the user's thread.
func TestThreadOpenCancelsPendingJoin(t *testing.T) {
	app, _ := linkTestApp(t)
	fns := channelFuncsForTest(app)
	fns.Join = func(_ ids.TeamID, id ids.ChannelID, name string) core.Msg {
		return ChannelJoinedMsg{ID: string(id), Name: name}
	}
	setChannelFuncsForTest(app, fns)
	app.activeChannelID = "C054JFCBN69"
	app.setThreadFetcherForTest(func(ids.ChannelID, ids.ThreadTS) core.Msg { return nil })

	_, joinCmd := app.Update(OpenLinkMsg{URL: "https://myteam.slack.com/archives/C0FAKEAAAA/p1779284733270139"})
	var joined ChannelJoinedMsg
	for _, m := range drainCmd(joinCmd) {
		if cj, ok := m.(ChannelJoinedMsg); ok {
			joined = cj
		}
	}
	if joined.ID == "" {
		t.Fatal("the join command produced no ChannelJoinedMsg")
	}

	// The user opens a thread while the join is in flight.
	app.openThreadPanel(messages.MessageItem{TS: "1.0", ThreadTS: "1.0", ReplyCount: 1, Text: "thread"}, "C054JFCBN69", "1.0")
	if got := app.threadPanel.ThreadTS(); got != "1.0" {
		t.Fatalf("thread TS = %q, want the user-opened thread", got)
	}

	_, cmd := app.Update(joined)
	for _, m := range drainCmd(cmd) {
		if cs, ok := m.(ChannelSelectedMsg); ok && cs.ID == "C0FAKEAAAA" {
			t.Fatalf("a join superseded by a thread open replaced the thread: %+v", cs)
		}
	}
	if got := app.threadPanel.ThreadTS(); got != "1.0" {
		t.Fatalf("the join's result moved focus off the thread (thread now %q)", got)
	}
}

// Starting a link join with a `/` search active ends the search: its
// status line goes, its reply would be dropped, and no later search
// jump can strand the join that link jump started.
func TestLinkJoinEndsActiveSearch(t *testing.T) {
	app, _ := linkTestApp(t)
	fns := channelFuncsForTest(app)
	fns.Join = func(_ ids.TeamID, id ids.ChannelID, name string) core.Msg {
		return ChannelJoinedMsg{ID: string(id), Name: name}
	}
	setChannelFuncsForTest(app, fns)
	app.activeChannelID = "C054JFCBN69"
	app.search = &activeSearch{query: "needle", matches: []string{"9.0"}, idx: 0}
	searchGen := app.searchGen
	app.statusbar.SetSearch("/needle  1/1")

	_, joinCmd := app.Update(OpenLinkMsg{URL: "https://myteam.slack.com/archives/C0FAKEAAAA/p1779284733270139"})
	var joined ChannelJoinedMsg
	for _, m := range drainCmd(joinCmd) {
		if cj, ok := m.(ChannelJoinedMsg); ok {
			joined = cj
		}
	}
	if joined.ID == "" {
		t.Fatal("the join command produced no ChannelJoinedMsg")
	}

	if app.search != nil {
		t.Error("the active search survived the link jump")
	}
	if got := statusbarText(app); strings.Contains(got, "/needle") {
		t.Errorf("status bar = %q, want the search status cleared", got)
	}

	// The earlier search's reply is dropped, not jumped.
	app.Update(ChannelSearchResultsMsg{
		ChannelID: "C054JFCBN69",
		Query:     "needle",
		TSes:      []string{"9.0"},
		Gen:       searchGen,
	})

	// The join still opens its channel.
	_, cmd := app.Update(joined)
	for _, m := range drainCmd(cmd) {
		if cs, ok := m.(ChannelSelectedMsg); ok {
			app.Update(cs)
		}
	}
	if app.activeChannelID != "C0FAKEAAAA" {
		t.Fatalf("active channel = %q, want the joined channel", app.activeChannelID)
	}
}

// A search reply landing after a link jump started must not cancel the
// jump's join: the search's own jump would bump linkSeq and strand the
// join, adding its channel to the sidebar without opening it.
func TestSearchReplyAfterLinkJumpDoesNotCancelJoin(t *testing.T) {
	app, _ := linkTestApp(t)
	fns := channelFuncsForTest(app)
	fns.Join = func(_ ids.TeamID, id ids.ChannelID, name string) core.Msg {
		return ChannelJoinedMsg{ID: string(id), Name: name}
	}
	setChannelFuncsForTest(app, fns)
	app.activeChannelID = "C054JFCBN69"

	// A / search is in flight for the channel.
	app.search = &activeSearch{query: "needle", matches: []string{"9.0"}, idx: 0}
	searchGen := app.searchGen

	// The user opens an unknown-channel permalink; the join starts.
	_, joinCmd := app.Update(OpenLinkMsg{URL: "https://myteam.slack.com/archives/C0FAKEAAAA/p1779284733270139"})
	var joined ChannelJoinedMsg
	for _, m := range drainCmd(joinCmd) {
		if cj, ok := m.(ChannelJoinedMsg); ok {
			joined = cj
		}
	}
	if joined.ID == "" {
		t.Fatal("the join command produced no ChannelJoinedMsg")
	}

	// The earlier search's reply lands now: it must be dropped as
	// superseded by the jump, not run its own jump.
	app.Update(ChannelSearchResultsMsg{
		ChannelID: "C054JFCBN69",
		Query:     "needle",
		TSes:      []string{"9.0"},
		Gen:       searchGen,
	})

	// The join still opens its channel and selects the linked message.
	_, cmd := app.Update(joined)
	for _, m := range drainCmd(cmd) {
		if cs, ok := m.(ChannelSelectedMsg); ok {
			app.Update(cs)
		}
	}
	if app.activeChannelID != "C0FAKEAAAA" {
		t.Fatalf("active channel = %q, want the joined channel", app.activeChannelID)
	}
}
func TestOpenLink_UnknownDMReopensAfterLeaving(t *testing.T) {
	app, _ := linkTestApp(t)
	app.setChannelInfoForTest(func(context.Context, ids.TeamID, ids.ChannelID) (core.ChannelInfo, error) {
		return core.ChannelInfo{Type: "dm"}, nil
	})
	app.activeChannelID = "C054JFCBN69"

	// Open the unknown DM by ID.
	_, cmd := app.Update(OpenLinkMsg{URL: "https://myteam.slack.com/archives/D0FAKE12345/p1779284733270139"})
	for _, m := range drainCmd(cmd) {
		app.Update(m)
	}
	if app.activeChannelID != "D0FAKE12345" {
		t.Fatalf("active channel = %q, want the DM", app.activeChannelID)
	}

	// Leave it for a channel the list knows.
	app.Update(ChannelSelectedMsg{ID: "C054JFCBN69", Name: "general", Type: "channel", TeamID: "T1"})

	// Back to the DM through applyLocation (the Back/Forward and thread-p
	// path): Lookup still cannot resolve it, but the App remembers it.
	backCmd, ok := app.applyLocation(Location{
		TeamID:    "T1",
		ChannelID: "D0FAKE12345",
		MessageTS: "1779284733.270139",
	}, false)
	if !ok {
		t.Fatal("applyLocation refused the by-ID DM after it had been opened")
	}
	var selected *ChannelSelectedMsg
	for _, m := range drainCmd(backCmd) {
		if cs, ok := m.(ChannelSelectedMsg); ok {
			selected = &cs
		}
	}
	if selected == nil || selected.ID != "D0FAKE12345" || selected.Type != "dm" {
		t.Fatalf("reopened = %+v, want the DM", selected)
	}
}

// Opening the selected message's thread must open THAT message's thread:
// a bot message later in the channel must not become the parent.
func TestOpenThreadForSelectedMessage_UsesSelectedParent(t *testing.T) {
	app := newTestApp(t, withSize(100, 40), withActiveChannel("C1"))
	app.SetUserNames(map[string]string{"UBOT": "chai-bot", "U1": "mtsirkin"})
	app.setThreadFetcherForTest(func(ids.ChannelID, ids.ThreadTS) core.Msg { return nil })
	msgs := []messages.MessageItem{
		{TS: "1.0", UserID: "UBOT", UserName: "chai-bot", Text: "join us"},
		{TS: "2.0", UserID: "U1", UserName: "mtsirkin", Text: "i do not use apenai now", ReplyCount: 1, ThreadTS: "2.0"},
		{TS: "3.0", UserID: "UBOT", UserName: "chai-bot", Text: "moved to a new cluster"},
	}
	app.messagepane.SetMessages(msgs)
	app.messagepane.SelectByIndex(1)

	cmd := app.openThreadForSelectedMessage()

	if !app.threadVisible {
		t.Fatal("thread did not open")
	}
	if got := app.threadPanel.ParentMsg(); got.TS != "2.0" || got.UserName != "mtsirkin" {
		t.Fatalf("thread parent = %+v, want mtsirkin's 2.0", got)
	}
	if got := app.threadPanel.ThreadTS(); got != "2.0" {
		t.Fatalf("thread ts = %q, want 2.0", got)
	}
	_ = cmd
}

// Back must return to a DM opened by ID from a permalink: the history
// walk's lookup check now consults openedConversations, not just the
// workspace's conversation list.
func TestNavigateBack_ReturnsToOpenedDM(t *testing.T) {
	app, _ := linkTestApp(t)
	app.setChannelInfoForTest(func(context.Context, ids.TeamID, ids.ChannelID) (core.ChannelInfo, error) {
		return core.ChannelInfo{Type: "dm"}, nil
	})
	app.activeChannelID = "C054JFCBN69"
	// Open the unknown DM by ID.
	_, cmd := app.Update(OpenLinkMsg{URL: "https://myteam.slack.com/archives/D0FAKE12345/p1779284733270139"})
	for _, m := range drainCmd(cmd) {
		app.Update(m)
	}
	if app.activeChannelID != "D0FAKE12345" {
		t.Fatalf("active channel = %q, want the DM", app.activeChannelID)
	}

	// Leave it, then go back.
	app.Update(ChannelSelectedMsg{ID: "C054JFCBN69", Name: "general", Type: "channel", TeamID: "T1"})
	back := app.walkNavCmd(-1)
	var selected *ChannelSelectedMsg
	for _, m := range drainCmd(back) {
		if cs, ok := m.(ChannelSelectedMsg); ok {
			selected = &cs
		}
	}
	if selected == nil || selected.ID != "D0FAKE12345" {
		t.Fatalf("back = %+v, want the opened DM", selected)
	}
}
