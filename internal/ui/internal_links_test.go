package ui

import (
	"context"
	"errors"
	"github.com/gammons/slk/internal/ui/compose"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/bubbles/entrylist"
	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/ui/messages"
)

// A #channel mention renders as a clickable internal link: the click
// produces OpenLinkMsg, and the App opens the channel in place.
func TestChannelMentionClickOpensChannel(t *testing.T) {
	a := newTestApp(t, withSize(120, 60), withActiveChannel("C0"),
		withMessages(messages.MessageItem{
			TS: "1.0", UserName: "alice",
			Text: "Please open a request in <#C123|help-desk>.",
		}))
	a.channelFinder.SetItems([]core.ChannelFinderItem{
		{ID: "C123", Name: "help-desk", Type: "channel", Joined: true},
	})
	_ = a.View()
	_ = a.View()

	rects := a.messagepane.LastHitsForKindForTest(entrylist.HitLink)
	if len(rects) == 0 {
		t.Fatal("channel mention rendered no link hit rect")
	}
	h := rects[0]
	if !strings.HasPrefix(h.FileID, "slack://channel?") {
		t.Fatalf("mention hit URL = %q, want a slack://channel link", h.FileID)
	}
	cmd := clickAtContent(a, (h.ColStart+h.ColEnd)/2, (h.RowStart+h.RowEnd)/2)
	if cmd == nil {
		t.Fatal("clicking the mention produced no command")
	}
	clicked := cmd()
	open, ok := clicked.(OpenLinkMsg)
	if !ok {
		t.Fatalf("click produced %T, want OpenLinkMsg", clicked)
	}

	_, cmd = a.Update(open)
	var selected *ChannelSelectedMsg
	for _, msg := range drainBatch(cmd) {
		if cs, ok := msg.(ChannelSelectedMsg); ok {
			selected = &cs
		}
	}
	if selected == nil {
		t.Fatal("opening the mention dispatched no ChannelSelectedMsg")
	}
	if selected.ID != "C123" || selected.Name != "help-desk" || selected.Type != "channel" {
		t.Errorf("selected = %+v, want C123/help-desk/channel", selected)
	}
}

// A mention of a channel the user is not in asks for a join, using the
// label the mention carried.
func TestChannelMentionClickJoinsUnknownChannel(t *testing.T) {
	a := newTestApp(t, withActiveChannel("C0"))
	var joined []string
	setChannelFuncsForTest(a, core.ChannelServiceFuncs{
		Lookup: func(ids.ChannelID) (string, string, bool) { return "", "", false },
		Join: func(_ ids.TeamID, id ids.ChannelID, name string) core.Msg {
			joined = append(joined, string(id)+"/"+name)
			return ChannelJoinedMsg{ID: string(id), Name: name}
		},
	})

	_, cmd := a.Update(OpenLinkMsg{URL: "slack://channel?id=C999&name=help-scratch"})
	drainBatch(cmd)

	if len(joined) != 1 || joined[0] != "C999/help-scratch" {
		t.Fatalf("joins = %v, want C999/help-scratch", joined)
	}
}

// A slack:// target slk does not know is refused in-app; it never goes
// to the OS launcher.
func TestUnknownSlackLinkIsRefused(t *testing.T) {
	a := newTestApp(t)
	a.Update(OpenLinkMsg{URL: "slack://app?team=T1&id=A1"})
	if got := statusbarText(a); !strings.Contains(got, "can't open this Slack link") {
		t.Errorf("status bar = %q, want the refusal toast", got)
	}
}

// A channel link with no channel id is refused rather than joining "".
func TestChannelMentionWithoutIDIsRefused(t *testing.T) {
	a := newTestApp(t)
	a.Update(OpenLinkMsg{URL: "slack://channel?name=general"})
	if got := statusbarText(a); !strings.Contains(got, "no channel") {
		t.Errorf("status bar = %q, want the missing-channel toast", got)
	}
}

// The keyboard route offers the mention too: with only a mention in the
// message, `o` dispatches its internal link directly.
func TestChannelMentionKeyboardOpen(t *testing.T) {
	a := newTestApp(t, withSize(120, 60), withActiveChannel("C0"),
		withMessages(messages.MessageItem{
			TS: "1.0", UserName: "alice",
			Text: "Please open a request in <#C123|help-desk>.",
		}))
	focusMessages(t, a)
	a.channelFinder.SetItems([]core.ChannelFinderItem{
		{ID: "C123", Name: "help-desk", Type: "channel", Joined: true},
	})

	var selected *ChannelSelectedMsg
	for _, msg := range pressKey(t, a, keyPress('o')) {
		if cs, ok := msg.(ChannelSelectedMsg); ok {
			selected = &cs
		}
	}
	if selected == nil || selected.ID != "C123" {
		t.Fatalf("o on a mention-only message selected %+v, want C123", selected)
	}
}

// A malformed Slack link is refused in-app; it must never be handed to
// the OS browser.
func TestMalformedSlackLinkIsRefused(t *testing.T) {
	a := newTestApp(t)
	opened := ""
	a.browserOpener = func(rawURL string) tea.Cmd {
		opened = rawURL
		return nil
	}

	a.Update(OpenLinkMsg{URL: "slack://app/%zz"})

	if opened != "" {
		t.Errorf("malformed Slack link was handed to the browser: %q", opened)
	}
	if got := statusbarText(a); !strings.Contains(got, "can't open this Slack link") {
		t.Errorf("status bar = %q, want the refusal toast", got)
	}
}

// The link picker labels internal Slack links as in-app.
func TestSlackLinkOpensInApp(t *testing.T) {
	a := newTestApp(t)
	if !a.linkOpensInApp("slack://channel?id=C1&name=general") {
		t.Error("internal channel link labeled external")
	}
	if !a.linkOpensInApp("slack://app/%zz") {
		t.Error("malformed internal link labeled external; routing refuses it in-app")
	}
}

// A finder item marked not-joined asks for a join even though Lookup
// knows the channel (Lookup also holds browseable, unjoined channels).
func TestChannelMentionClickJoinsBrowseableChannel(t *testing.T) {
	a := newTestApp(t, withActiveChannel("C0"))
	var joined []string
	a.channelFinder.SetItems([]core.ChannelFinderItem{
		{ID: "C777", Name: "browseable", Type: "channel", Joined: false},
	})
	setChannelFuncsForTest(a, core.ChannelServiceFuncs{
		Lookup: func(ids.ChannelID) (string, string, bool) { return "browseable", "channel", true },
		Join: func(_ ids.TeamID, id ids.ChannelID, name string) core.Msg {
			joined = append(joined, string(id)+"/"+name)
			return ChannelJoinedMsg{ID: string(id), Name: name}
		},
	})

	_, cmd := a.Update(OpenLinkMsg{URL: "slack://channel?id=C777&name=browseable"})
	drainBatch(cmd)

	if len(joined) != 1 || joined[0] != "C777/browseable" {
		t.Fatalf("joins = %v, want C777/browseable", joined)
	}
}

// A refused join is reported: a click that ends in silence reads as a
// broken link.
func TestJoinFailureToasts(t *testing.T) {
	a := newTestApp(t)
	a.Update(ChannelJoinFailedMsg{ID: "C9", Name: "secret", Err: errors.New("not_allowed")})
	if got := statusbarText(a); !strings.Contains(got, "Could not join #secret") || !strings.Contains(got, "not_allowed") {
		t.Errorf("status bar = %q, want the join-failure toast with its reason", got)
	}
}

// A resolved bare mention carries its name in the renderer's map, not in
// the keyboard URL. The join must still find it instead of refusing.
func TestChannelMentionClickUsesResolvedName(t *testing.T) {
	a := newTestApp(t, withActiveChannel("C0"))
	a.channelNames = map[string]string{"C9": "ops"}
	var joined []string
	setChannelFuncsForTest(a, core.ChannelServiceFuncs{
		Lookup: func(ids.ChannelID) (string, string, bool) { return "", "", false },
		Join: func(_ ids.TeamID, id ids.ChannelID, name string) core.Msg {
			joined = append(joined, string(id)+"/"+name)
			return ChannelJoinedMsg{ID: string(id), Name: name}
		},
	})

	_, cmd := a.Update(OpenLinkMsg{URL: "slack://channel?id=C9"})
	drainBatch(cmd)

	if len(joined) != 1 || joined[0] != "C9/ops" {
		t.Fatalf("joins = %v, want C9/ops", joined)
	}
}

// A bare mention has no label in its extracted URL; the picker names it
// from the URL's own name or the renderer's resolved map.
func TestInternalLinkLabel(t *testing.T) {
	a := newTestApp(t)
	a.channelNames = map[string]string{"C9": "ops"}
	a.userNames = map[string]string{"U9": "ada"}
	cases := []struct{ raw, label, want string }{
		{"slack://user?id=U9", "", "@ada"},
		{"slack://user?team=T1&id=U9", "@Ada L", "@Ada L"},
		{"slack://user?id=U404", "", ""},
		{messages.DMLinkURL("U9"), "", "@ada"},
		{messages.DMLinkURL("U9"), "@bob", "@bob"},
		{messages.DMLinkURL("U404"), "", ""},
		{"slack://channel?id=C9", "", "#ops"},
		{"slack://channel?id=C9&name=eng", "", "#eng"},
		{"slack://channel?id=C9&name=eng", "#custom", "#custom"},
		{"slack://channel?id=C404", "", ""},
		{"https://example.com", "", ""},
	}
	for _, tc := range cases {
		if got := a.internalLinkLabel(tc.raw, tc.label); got != tc.want {
			t.Errorf("internalLinkLabel(%q, %q) = %q, want %q", tc.raw, tc.label, got, tc.want)
		}
	}
}

// A person's slack:// deep link (Jira links the issue's creator this
// way) opens their profile dialog, as P does for a message's author.
func TestUserDeepLinkOpensProfile(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"))
	var fetched []string
	a.setProfileFetcherForTest(func(_ context.Context, teamID, userID string) (core.UserProfile, error) {
		fetched = append(fetched, teamID+"/"+userID)
		return core.UserProfile{DisplayName: "Ada"}, nil
	})
	opened := ""
	a.browserOpener = func(rawURL string) tea.Cmd { opened = rawURL; return nil }

	_, cmd := a.Update(OpenLinkMsg{URL: "slack://user?team=T1&id=UFAKE0001"})
	drainBatch(cmd)

	if a.mode != ModeUserProfile || !a.userProfile.IsVisible() {
		t.Fatalf("mode = %v, profile visible = %v; want the profile dialog", a.mode, a.userProfile.IsVisible())
	}
	if team, user := a.userProfile.Target(); team != "T1" || user != "UFAKE0001" {
		t.Errorf("profile target = %s/%s, want T1/UFAKE0001", team, user)
	}
	if len(fetched) != 1 || fetched[0] != "T1/UFAKE0001" {
		t.Errorf("profile fetches = %v, want [T1/UFAKE0001]", fetched)
	}
	if opened != "" {
		t.Errorf("user deep link went to the browser: %q", opened)
	}
}

// A user link without an id, or naming a bot, opens nothing and leaves
// the mode alone.
func TestUserDeepLinkWithoutPersonIsRefused(t *testing.T) {
	for _, raw := range []string{"slack://user?team=T1", "slack://user?id=BFAKE0001"} {
		a := newTestApp(t, withMode(ModeInsert))
		a.Update(OpenLinkMsg{URL: raw})
		if a.mode != ModeInsert {
			t.Errorf("%s: mode = %v, want insert mode kept", raw, a.mode)
		}
		if got := statusbarText(a); !strings.Contains(got, noProfileLinkToast) {
			t.Errorf("%s: status bar = %q, want %q", raw, got, noProfileLinkToast)
		}
	}
}

// A click on a person's link while typing leaves insert mode first, as
// Esc does: the dialog closes to normal mode, so a focused composer
// left behind would take no keys.
func TestUserDeepLinkFromInsertModeLeavesInsert(t *testing.T) {
	a := newTestApp(t, withActiveTeam("T1"), withMode(ModeInsert))
	a.compose.Focus()
	a.setProfileFetcherForTest(func(context.Context, string, string) (core.UserProfile, error) {
		return core.UserProfile{}, nil
	})

	_, cmd := a.Update(OpenLinkMsg{URL: "slack://user?id=UFAKE0001"})
	drainBatch(cmd)
	if a.mode != ModeUserProfile {
		t.Fatalf("mode = %v, want ModeUserProfile", a.mode)
	}
	if composeFocused(&a.compose) {
		t.Error("composer still focused behind the profile dialog")
	}
	a.Update(keyPress('q'))
	if a.mode != ModeNormal || composeFocused(&a.compose) {
		t.Errorf("after closing: mode = %v, composer focused = %v; want normal, blurred", a.mode, composeFocused(&a.compose))
	}
}

// Over another dialog (an app's modal, say) the link opens nothing: the
// profile dialog would close to normal mode and strand the one below.
func TestUserDeepLinkOverADialogIsRefused(t *testing.T) {
	a := newTestApp(t, withMode(ModeAppView))
	a.Update(OpenLinkMsg{URL: "slack://user?id=UFAKE0001"})
	if a.mode != ModeAppView || a.userProfile.IsVisible() {
		t.Errorf("mode = %v, profile visible = %v; want the app view left alone", a.mode, a.userProfile.IsVisible())
	}
}

// composeFocused reports whether c takes typed keys (a blurred textarea
// ignores them), through afterKeyValue since compose has no getter.
func composeFocused(c *compose.Model) bool {
	before := c.Value()
	focused := afterKeyValue(c, 'z') != before
	c.SetValue(before)
	return focused
}

// An @user mention picked from `o` opens the DM with that person,
// never the browser; a bot ID is refused.
func TestDMLinkOpensConversation(t *testing.T) {
	a := newTestApp(t, newMessageOpts()...)
	a.browserOpener = func(rawURL string) tea.Cmd { t.Errorf("went to the browser: %q", rawURL); return nil }

	_, cmd := a.Update(OpenLinkMsg{URL: messages.DMLinkURL("U42")})
	if cmd == nil {
		t.Fatal("cmd = nil, want the OpenConversation cmd")
	}
	got, ok := cmd().(openedConversationMsg)
	if !ok || len(got.userIDs) != 1 || got.userIDs[0] != "U42" {
		t.Fatalf("opened %+v, want the DM with U42", got)
	}
	// Opened like a #channel link: normal mode, composer not focused.
	a.Update(NewMessageOpenedMsg{ChannelID: "D42", UserIDs: []string{"U42"}, RequestID: got.reqID})
	if a.mode != ModeNormal || composeFocused(&a.compose) {
		t.Errorf("mode = %v, compose focused = %v; want normal mode, blurred", a.mode, composeFocused(&a.compose))
	}

	// Ctrl+N while a mention's DM is still opening: the picker wins and
	// the late reply is dropped, so the picker stays usable.
	_, cmd = a.Update(OpenLinkMsg{URL: messages.DMLinkURL("U43")})
	late := cmd().(openedConversationMsg)
	a.Update(EnterNewMessageMsg{})
	a.Update(NewMessageOpenedMsg{ChannelID: "D43", UserIDs: []string{"U43"}, RequestID: late.reqID})
	if a.mode != ModeNewMessage || !a.newMessagePicker.IsVisible() {
		t.Errorf("mode = %v, picker visible = %v; want the picker open", a.mode, a.newMessagePicker.IsVisible())
	}
	a.SetMode(ModeNormal)

	_, cmd = a.Update(OpenLinkMsg{URL: messages.DMLinkURL("B1")})
	drainBatch(cmd)
	if !strings.Contains(statusbarText(a), "can't open a DM") {
		t.Errorf("bot mention toast = %q, want a refusal", statusbarText(a))
	}
}
