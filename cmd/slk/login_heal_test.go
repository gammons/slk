package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/gammons/slk/internal/browserbridge"
	slackclient "github.com/gammons/slk/internal/slack"
)

// fakeAuth accepts "xoxc-<team>" and answers with that team and a stable
// user ID for it.
func fakeAuth(token, cookie string) (slackclient.Token, error) {
	if !strings.HasPrefix(token, "xoxc-") {
		return slackclient.Token{}, errors.New("invalid_auth")
	}
	team := strings.TrimPrefix(token, "xoxc-")
	return slackclient.Token{
		AccessToken: token,
		Cookie:      cookie,
		TeamID:      team,
		TeamName:    "Team " + team,
		Domain:      strings.ToLower(team),
		UserID:      "U-" + team,
	}, nil
}

type healRec struct {
	requests int
	asks     int
	checked  []string
	saved    map[string]slackclient.Token
}

type healMint func(ctx context.Context, domain, cookie string) (string, error)

func newHealer(r *healRec, dead map[string]error, mint healMint, request func(accept func(browserbridge.Session) (bool, error)) error, answer bool) loginHealer {
	r.saved = map[string]slackclient.Token{}
	if mint == nil {
		mint = func(_ context.Context, domain, _ string) (string, error) {
			return "xoxc-" + strings.ToUpper(domain), nil
		}
	}
	h := loginHealer{
		check: func(t slackclient.Token) (string, error) {
			r.checked = append(r.checked, t.TeamID)
			if err := dead[t.TeamID]; err != nil {
				return "", err
			}
			return t.UserID, nil
		},
		mint: minter(mint),
		auth: fakeAuth,
		save: func(t slackclient.Token) error { r.saved[t.TeamID] = t; return nil },
		logf: func(string, ...any) {},
	}
	if request != nil {
		h.request = func(_ context.Context, accept func(browserbridge.Session) (bool, error)) error {
			r.requests++
			return request(accept)
		}
	}
	if answer {
		h.ask = func(string) bool { r.asks++; return true }
	} else if request != nil {
		h.ask = func(string) bool { r.asks++; return false }
	}
	return h
}

func loginTok(team string) slackclient.Token {
	return slackclient.Token{AccessToken: "old", Cookie: "c-old", TeamID: team, TeamName: "Team " + team,
		Domain: strings.ToLower(team), UserID: "U-" + team, Source: slackclient.TokenSourceLogin}
}

var errDead = errors.New("auth test failed: invalid_auth")

// deadCookieMint fails for the saved cookie, and mints for any new one.
func deadCookieMint(_ context.Context, domain, cookie string) (string, error) {
	if cookie == "c-old" || cookie == "xoxd-stale" {
		return "", errors.New("mint: not signed in")
	}
	return "xoxc-" + strings.ToUpper(domain), nil
}

// modernSlackMint models today's Slack: the workspace page no longer embeds
// api_token, so page-scrape minting fails for every cookie.
func modernSlackMint(_ context.Context, _, _ string) (string, error) {
	return "", errors.New("mint token: api_token not found")
}

func TestHealLeavesLiveAndForeignTokensAlone(t *testing.T) {
	var r healRec
	desktop := slackclient.Token{AccessToken: "x", TeamID: "T2"}
	h := newHealer(&r, nil, nil, nil, true)
	out := h.heal(context.Background(), []slackclient.Token{loginTok("T1"), desktop})
	if out[0] != loginTok("T1") || out[1] != desktop {
		t.Errorf("tokens changed: %+v", out)
	}
	if len(r.checked) != 1 || r.checked[0] != "T1" {
		t.Errorf("checked %v, want only the self-managed token", r.checked)
	}
	if r.requests+r.asks != 0 {
		t.Errorf("live token must not ask for a browser session: %+v", r)
	}
}

// A live token saved before UserID was recorded backfills it, so a later
// renewal can verify the account.
func TestHealBackfillsUserIDOnLiveSession(t *testing.T) {
	var r healRec
	h := newHealer(&r, nil, nil, nil, true)
	h.check = func(slackclient.Token) (string, error) { return "U1", nil }
	tok := loginTok("T1")
	tok.UserID = ""
	out := h.heal(context.Background(), []slackclient.Token{tok})
	if out[0].UserID != "U1" || out[0].AccessToken != tok.AccessToken || out[0].Cookie != tok.Cookie {
		t.Errorf("token = %+v, want unchanged credentials with UserID U1", out[0])
	}
	if r.saved["T1"].UserID != "U1" {
		t.Errorf("saved = %+v, want UserID U1 backfilled", r.saved)
	}
	if r.asks+r.requests != 0 {
		t.Errorf("backfill must not ask for a browser: %+v", r)
	}
}

// Offline is not signed out: no minting, no prompt.
func TestHealIgnoresNetworkErrors(t *testing.T) {
	var r healRec
	h := newHealer(&r, map[string]error{"T1": errors.New("dial tcp: no route to host")}, nil, nil, true)
	out := h.heal(context.Background(), []slackclient.Token{loginTok("T1")})
	if out[0] != loginTok("T1") || r.requests+r.asks != 0 {
		t.Errorf("network error treated as expiry: %+v %+v", out[0], r)
	}
}

// The common expiry is just an aged xoxc: mint from the saved cookie with no
// browser, no listener, and no prompt.
func TestHealRenewsFromSavedCookieWithoutBrowser(t *testing.T) {
	var r healRec
	h := newHealer(&r, map[string]error{"T1": errDead}, nil, nil, true)
	out := h.heal(context.Background(), []slackclient.Token{loginTok("T1")})
	if out[0].AccessToken != "xoxc-T1" || out[0].Cookie != "c-old" || out[0].Source != slackclient.TokenSourceLogin {
		t.Errorf("not renewed: %+v", out[0])
	}
	if r.saved["T1"].AccessToken != "xoxc-T1" {
		t.Errorf("renewed token not saved: %+v", r.saved)
	}
	if r.asks+r.requests != 0 {
		t.Errorf("a stored cookie must renew without a browser: %+v", r)
	}
}

// A browser-sourced token is renewed the same way.
func TestHealRenewsBrowserSourceToken(t *testing.T) {
	var r healRec
	h := newHealer(&r, map[string]error{"T1": errDead}, nil, nil, true)
	tok := loginTok("T1")
	tok.Source = slackclient.TokenSourceBrowser
	out := h.heal(context.Background(), []slackclient.Token{tok})
	if out[0].AccessToken != "xoxc-T1" || out[0].Source != slackclient.TokenSourceBrowser {
		t.Errorf("not renewed: %+v", out[0])
	}
}

// When Slack ended the session too, one browser request supplies a fresh
// cookie for every expired workspace (legacy page-scrape path).
func TestHealRenewsAllFromFreshBrowserCookie(t *testing.T) {
	var r healRec
	request := func(accept func(browserbridge.Session) (bool, error)) error {
		done, err := accept(browserbridge.Session{Cookie: "xoxd-new"})
		if err != nil || !done {
			t.Errorf("accept(xoxd-new) = %v, %v, want done", done, err)
		}
		return nil
	}
	h := newHealer(&r, map[string]error{"T1": errDead, "T2": errDead}, deadCookieMint, request, true)
	out := h.heal(context.Background(), []slackclient.Token{loginTok("T1"), loginTok("T2")})
	if out[0].AccessToken != "xoxc-T1" || out[1].AccessToken != "xoxc-T2" {
		t.Errorf("not renewed: %+v", out)
	}
	if out[0].Cookie != "xoxd-new" || out[1].Cookie != "xoxd-new" {
		t.Errorf("cookies not updated: %+v", out)
	}
	if r.asks != 1 || r.requests != 1 {
		t.Errorf("asks=%d requests=%d, want 1 each", r.asks, r.requests)
	}
	if r.saved["T1"].AccessToken != "xoxc-T1" || r.saved["T2"].AccessToken != "xoxc-T2" {
		t.Errorf("saved = %+v", r.saved)
	}
}

// Modern Slack: page-scrape minting fails, but the extension supplies each
// workspace's xoxc token from localStorage alongside the cookie.
func TestHealRenewsFromExtensionTokens(t *testing.T) {
	var r healRec
	request := func(accept func(browserbridge.Session) (bool, error)) error {
		session := browserbridge.Session{
			Cookie: "xoxd-new",
			Tokens: map[string]string{"T1": "xoxc-T1", "T2": "xoxc-T2"},
		}
		done, err := accept(session)
		if err != nil || !done {
			t.Errorf("accept(tokens) = %v, %v, want done", done, err)
		}
		return nil
	}
	h := newHealer(&r, map[string]error{"T1": errDead, "T2": errDead}, modernSlackMint, request, true)
	out := h.heal(context.Background(), []slackclient.Token{loginTok("T1"), loginTok("T2")})
	for i, team := range []string{"T1", "T2"} {
		if out[i].AccessToken != "xoxc-"+team || out[i].Cookie != "xoxd-new" || out[i].Source != slackclient.TokenSourceLogin {
			t.Errorf("tokens renewed: %+v", out[i])
		}
		if r.saved[team].AccessToken != "xoxc-"+team {
			t.Errorf("saved %s = %+v", team, r.saved[team])
		}
	}
	if r.asks != 1 || r.requests != 1 {
		t.Errorf("asks=%d requests=%d, want 1 each", r.asks, r.requests)
	}
}

// The extension can push before Slack's client has written localConfig_v2 (or
// while a stale cookie is still around). The healer keeps waiting until a
// session with the workspace token arrives.
func TestHealRetriesUntilWorkspaceTokenArrives(t *testing.T) {
	var r healRec
	request := func(accept func(browserbridge.Session) (bool, error)) error {
		sessions := []browserbridge.Session{
			{Cookie: "xoxd-stale"},
			{Cookie: "xoxd-new"},
			{Cookie: "xoxd-new", Tokens: map[string]string{"T1": "xoxc-T1"}},
		}
		for _, s := range sessions {
			done, err := accept(s)
			if err != nil {
				return err
			}
			if done {
				return nil
			}
		}
		t.Error("session with workspace token never accepted")
		return nil
	}
	h := newHealer(&r, map[string]error{"T1": errDead}, modernSlackMint, request, true)
	out := h.heal(context.Background(), []slackclient.Token{loginTok("T1")})
	if out[0].AccessToken != "xoxc-T1" || out[0].Cookie != "xoxd-new" || r.saved["T1"].Cookie != "xoxd-new" {
		t.Errorf("not renewed from the extension token: %+v saved=%+v", out[0], r.saved)
	}
}

// Legacy-style cookie-only pushes still retry until a fresh cookie works.
func TestHealRetriesUntilFreshCookieWorks(t *testing.T) {
	var r healRec
	request := func(accept func(browserbridge.Session) (bool, error)) error {
		for _, c := range []string{"xoxd-stale", "xoxd-new"} {
			done, err := accept(browserbridge.Session{Cookie: c})
			if err != nil {
				return err
			}
			if done {
				return nil
			}
		}
		t.Error("fresh cookie never accepted")
		return nil
	}
	h := newHealer(&r, map[string]error{"T1": errDead}, deadCookieMint, request, true)
	out := h.heal(context.Background(), []slackclient.Token{loginTok("T1")})
	if out[0].AccessToken != "xoxc-T1" || out[0].Cookie != "xoxd-new" || r.saved["T1"].Cookie != "xoxd-new" {
		t.Errorf("not renewed from the fresh cookie: %+v saved=%+v", out[0], r.saved)
	}
}

func TestHealRespectsNo(t *testing.T) {
	var r healRec
	request := func(accept func(browserbridge.Session) (bool, error)) error {
		t.Error("request ran after the user said no")
		return nil
	}
	h := newHealer(&r, map[string]error{"T1": errDead}, deadCookieMint, request, false)
	out := h.heal(context.Background(), []slackclient.Token{loginTok("T1")})
	if out[0] != loginTok("T1") || r.requests != 0 || r.asks != 1 || len(r.saved) != 0 {
		t.Errorf("a no must leave everything alone: %+v %+v", out[0], r)
	}
}

// Not on a terminal (or no bridge paired): no request, no ask.
func TestHealWithoutBrowserSourceDoesNothing(t *testing.T) {
	var r healRec
	h := newHealer(&r, map[string]error{"T1": errDead}, deadCookieMint, nil, true)
	out := h.heal(context.Background(), []slackclient.Token{loginTok("T1")})
	if out[0] != loginTok("T1") || r.asks != 0 || r.requests != 0 || len(r.saved) != 0 {
		t.Errorf("unexpected change without a browser source: %+v %+v", out[0], r)
	}
}

// A session signed in as another workspace must not overwrite this one.
func TestHealRefusesOtherTeam(t *testing.T) {
	var r healRec
	other := func(_ context.Context, _, _ string) (string, error) { return "xoxc-T9", nil }
	request := func(accept func(browserbridge.Session) (bool, error)) error {
		done, err := accept(browserbridge.Session{Cookie: "xoxd-other"})
		if err != nil {
			return err
		}
		if done {
			t.Error("another team's session accepted")
		}
		return nil
	}
	h := newHealer(&r, map[string]error{"T1": errDead}, other, request, true)
	out := h.heal(context.Background(), []slackclient.Token{loginTok("T1")})
	if out[0] != loginTok("T1") || len(r.saved) != 0 {
		t.Errorf("other team's session accepted: %+v saved=%+v", out[0], r.saved)
	}
}

// The extension's token map can carry the wrong team's token under this
// workspace's ID; auth.test's team ID is authoritative.
func TestHealRefusesExtensionTokenForOtherTeam(t *testing.T) {
	var r healRec
	request := func(accept func(browserbridge.Session) (bool, error)) error {
		done, err := accept(browserbridge.Session{
			Cookie: "xoxd-new",
			Tokens: map[string]string{"T1": "xoxc-T9"},
		})
		if err != nil {
			return err
		}
		if done {
			t.Error("another team's token accepted")
		}
		return nil
	}
	h := newHealer(&r, map[string]error{"T1": errDead}, modernSlackMint, request, true)
	out := h.heal(context.Background(), []slackclient.Token{loginTok("T1")})
	if out[0] != loginTok("T1") || len(r.saved) != 0 {
		t.Errorf("other team's extension token accepted: %+v saved=%+v", out[0], r.saved)
	}
}

func TestHealRefusesRenewalForDifferentUser(t *testing.T) {
	t.Run("saved cookie", func(t *testing.T) {
		var r healRec
		h := newHealer(&r, map[string]error{"T1": errDead}, nil, nil, true)
		h.auth = func(token, cookie string) (slackclient.Token, error) {
			return slackclient.Token{
				AccessToken: token, Cookie: cookie, TeamID: "T1", TeamName: "Team T1",
				Domain: "t1", UserID: "U-OTHER",
			}, nil
		}
		h.confirmReplace = func(slackclient.Token, slackclient.Token) bool {
			t.Error("a known user mismatch must not prompt")
			return true
		}
		out := h.heal(context.Background(), []slackclient.Token{loginTok("T1")})
		if out[0] != loginTok("T1") || len(r.saved) != 0 {
			t.Errorf("other user's session accepted: %+v saved=%+v", out[0], r.saved)
		}
	})

	t.Run("extension token", func(t *testing.T) {
		var r healRec
		request := func(accept func(browserbridge.Session) (bool, error)) error {
			done, err := accept(browserbridge.Session{
				Cookie: "xoxd-new",
				Tokens: map[string]string{"T1": "xoxc-T1"},
			})
			if err != nil {
				return err
			}
			if done {
				t.Error("another user's extension session accepted")
			}
			return nil
		}
		h := newHealer(&r, map[string]error{"T1": errDead}, modernSlackMint, request, true)
		h.auth = func(token, cookie string) (slackclient.Token, error) {
			return slackclient.Token{
				AccessToken: token, Cookie: cookie, TeamID: "T1", TeamName: "Team T1",
				Domain: "t1", UserID: "U-OTHER",
			}, nil
		}
		h.confirmReplace = func(slackclient.Token, slackclient.Token) bool {
			t.Error("a known user mismatch must not prompt")
			return true
		}
		out := h.heal(context.Background(), []slackclient.Token{loginTok("T1")})
		if out[0] != loginTok("T1") || len(r.saved) != 0 {
			t.Errorf("other user's extension session accepted: %+v saved=%+v", out[0], r.saved)
		}
	})
}

// A saved session with no recorded user ID is only replaced after an
// explicit confirmation; non-interactive startup leaves it alone.
func TestHealConfirmsUnverifiedAccount(t *testing.T) {
	t.Run("confirmed", func(t *testing.T) {
		var r healRec
		h := newHealer(&r, map[string]error{"T1": errDead}, nil, nil, true)
		old := loginTok("T1")
		old.UserID = ""
		var gotOld, gotNew string
		h.confirmReplace = func(o, n slackclient.Token) bool {
			gotOld, gotNew = o.UserID, n.UserID
			return true
		}
		out := h.heal(context.Background(), []slackclient.Token{old})
		if gotOld != "" || gotNew != "U-T1" {
			t.Errorf("confirm identities = %q -> %q, want empty -> U-T1", gotOld, gotNew)
		}
		if out[0].AccessToken != "xoxc-T1" || out[0].UserID != "U-T1" || r.saved["T1"].UserID != "U-T1" {
			t.Errorf("confirmed replacement = %+v saved=%+v", out[0], r.saved)
		}
	})

	t.Run("declined", func(t *testing.T) {
		var r healRec
		h := newHealer(&r, map[string]error{"T1": errDead}, nil, nil, true)
		var old, want slackclient.Token
		want = loginTok("T1")
		old = want
		old.UserID = ""
		h.confirmReplace = func(slackclient.Token, slackclient.Token) bool { return false }
		out := h.heal(context.Background(), []slackclient.Token{old})
		if out[0] != old || len(r.saved) != 0 {
			t.Errorf("declined replacement changed token: %+v saved=%+v", out[0], r.saved)
		}
	})

	t.Run("non-interactive", func(t *testing.T) {
		var r healRec
		h := newHealer(&r, map[string]error{"T1": errDead}, nil, nil, true)
		old := loginTok("T1")
		old.UserID = ""
		out := h.heal(context.Background(), []slackclient.Token{old})
		if out[0] != old || len(r.saved) != 0 {
			t.Errorf("unverified replacement without confirmation: %+v saved=%+v", out[0], r.saved)
		}
	})
}

func TestHealStopsWaitingWhenReplacementDeclined(t *testing.T) {
	t.Run("last pending workspace", func(t *testing.T) {
		var r healRec
		request := func(accept func(browserbridge.Session) (bool, error)) error {
			done, err := accept(browserbridge.Session{
				Cookie: "xoxd-new",
				Tokens: map[string]string{"T1": "xoxc-T1"},
			})
			if err != nil {
				return err
			}
			if !done {
				t.Error("declined replacement left the workspace pending")
			}
			return nil
		}
		h := newHealer(&r, map[string]error{"T1": errDead}, modernSlackMint, request, true)
		old := loginTok("T1")
		old.UserID = ""
		prompts := 0
		h.confirmReplace = func(slackclient.Token, slackclient.Token) bool {
			prompts++
			return false
		}
		out := h.heal(context.Background(), []slackclient.Token{old})
		if prompts != 1 {
			t.Errorf("prompts = %d, want 1", prompts)
		}
		if out[0] != old || len(r.saved) != 0 {
			t.Errorf("declined replacement changed token: %+v saved=%+v", out[0], r.saved)
		}
	})

	t.Run("does not ask again on another session", func(t *testing.T) {
		var r healRec
		request := func(accept func(browserbridge.Session) (bool, error)) error {
			done, err := accept(browserbridge.Session{
				Cookie: "xoxd-new",
				Tokens: map[string]string{"T1": "xoxc-T1"},
			})
			if err != nil {
				return err
			}
			if done {
				t.Error("accepted before the remaining workspace renewed")
			}
			done, err = accept(browserbridge.Session{
				Cookie: "xoxd-new",
				Tokens: map[string]string{"T1": "xoxc-T1", "T2": "xoxc-T2"},
			})
			if err != nil {
				return err
			}
			if !done {
				t.Error("renewed workspace not settled")
			}
			return nil
		}
		h := newHealer(&r, map[string]error{"T1": errDead, "T2": errDead}, modernSlackMint, request, true)
		t1 := loginTok("T1")
		t1.UserID = ""
		t2 := loginTok("T2")
		prompts := 0
		h.confirmReplace = func(old, _ slackclient.Token) bool {
			prompts++
			if old.TeamID != "T1" {
				t.Errorf("prompted for %s, want T1", old.TeamID)
			}
			return false
		}
		out := h.heal(context.Background(), []slackclient.Token{t1, t2})
		if prompts != 1 {
			t.Errorf("prompts = %d, want 1", prompts)
		}
		if out[0] != t1 {
			t.Errorf("declined token changed: %+v", out[0])
		}
		if out[1].AccessToken != "xoxc-T2" || out[1].UserID != "U-T2" {
			t.Errorf("renewed token = %+v, want xoxc-T2 for U-T2", out[1])
		}
	})
}

func TestMintWorkspaceTokens(t *testing.T) {
	cookie := "xoxd-a/b+c="
	domains := []string{"other", "maruhub.enterprise", "bad"}
	mint := func(_ context.Context, domain, _ string) (string, error) {
		if domain == "bad" {
			return "", errors.New("mint token: api_token not found")
		}
		return "xoxc-" + strings.ToUpper(domain), nil
	}
	toks, failed := mintWorkspaceTokens(context.Background(), cookie, domains, mint, fakeAuth, slackclient.TokenSourceLogin)
	if len(toks) != 2 || toks[0].TeamID != "MARUHUB.ENTERPRISE" || toks[1].TeamID != "OTHER" {
		t.Fatalf("tokens = %+v", toks)
	}
	for _, tok := range toks {
		if tok.Source != slackclient.TokenSourceLogin {
			t.Errorf("%s: source %q", tok.TeamID, tok.Source)
		}
		if tok.Cookie != "xoxd-a%2Fb%2Bc%3D" {
			t.Errorf("%s: cookie %q not URL-encoded", tok.TeamID, tok.Cookie)
		}
	}
	if len(failed) != 1 || failed["bad"] == nil {
		t.Errorf("failed = %v, want bad", failed)
	}
}

func TestMintWorkspaceTokensAuthFailureAndNoMinter(t *testing.T) {
	domains := []string{"a", "b"}
	mint := func(_ context.Context, domain, _ string) (string, error) {
		if domain == "b" {
			return "bad", nil
		}
		return "xoxc-A", nil
	}
	toks, failed := mintWorkspaceTokens(context.Background(), "xoxd-a", domains, mint, fakeAuth, slackclient.TokenSourceBrowser)
	if len(toks) != 1 || toks[0].TeamID != "A" || toks[0].Source != slackclient.TokenSourceBrowser {
		t.Fatalf("tokens = %+v", toks)
	}
	if failed["b"] == nil {
		t.Errorf("failed = %v, want auth failure for b", failed)
	}
	toks, failed = mintWorkspaceTokens(context.Background(), "xoxd-a", domains, nil, fakeAuth, slackclient.TokenSourceLogin)
	if len(toks) != 0 || len(failed) != 2 {
		t.Errorf("no minter: toks=%v failed=%v", toks, failed)
	}
}

func TestAddWorkspaceMode(t *testing.T) {
	cases := []struct {
		args                 []string
		browser, login, fail bool
	}{
		{[]string{"--add-workspace"}, false, false, false},
		{[]string{"--add-workspace", "--browser"}, true, false, false},
		{[]string{"--add-workspace", "--login"}, false, true, false},
		{[]string{"--login", "--add-workspace"}, false, true, false},
		{[]string{"--login"}, false, false, true},
		{[]string{"--add-workspace", "--login", "--browser"}, false, false, true},
		{[]string{"--add-workspace", "--login", "--x"}, false, false, true},
	}
	for _, c := range cases {
		b, l, err := addWorkspaceMode(c.args)
		if (err != nil) != c.fail || b != c.browser || l != c.login {
			t.Errorf("%v: browser=%v login=%v err=%v", c.args, b, l, err)
		}
	}
}

// The login flow waits past a dead cookie, a live cookie with no workspace
// token yet, and refused/stale tokens, then validates the extension's tokens
// and saves only the chosen ones with Source=login.
func TestLoginFlowAcceptsExtensionTokens(t *testing.T) {
	st := newOnboardingStyles()
	saved := []slackclient.Token{}
	var gotCfg browserbridge.Config
	authCalls := 0
	flow := loginFlow{
		st: st,
		prepare: func() (browserbridge.Config, browserbridge.ExtensionPaths, bool, error) {
			return browserbridge.Config{Port: 1234, Secret: "s"}, browserbridge.ExtensionPaths{}, false, nil
		},
		wait: func(_ context.Context, cfg browserbridge.Config, accept func(browserbridge.Session) (bool, error)) error {
			gotCfg = cfg
			sessions := []browserbridge.Session{
				{Cookie: "xoxd-dead", Tokens: map[string]string{"T1": "xoxc-T1"}},
				{Cookie: "xoxd-live%2F"},
				{Cookie: "xoxd-live%2F", Tokens: map[string]string{"T1": "xoxc-bad"}},
				{Cookie: "xoxd-live%2F", Tokens: map[string]string{
					"T2": "xoxc-OTHER",
					"T1": "xoxc-ACME",
				}},
			}
			for _, s := range sessions {
				done, err := accept(s)
				if err != nil {
					return err
				}
				if done {
					return nil
				}
			}
			return errors.New("never accepted")
		},
		scrape: func(_ context.Context, cookie string) ([]string, error) {
			if cookie == "xoxd-dead" {
				return nil, nil
			}
			if cookie != "xoxd-live%2F" {
				t.Errorf("scrape cookie = %q, want encoded live cookie", cookie)
			}
			return []string{"acme", "other"}, nil
		},
		auth: func(token, cookie string) (slackclient.Token, error) {
			authCalls++
			if cookie != "xoxd-live%2F" {
				t.Errorf("auth cookie = %q", cookie)
			}
			if token == "xoxc-bad" {
				return slackclient.Token{}, errors.New("invalid_auth")
			}
			return fakeAuth(token, cookie)
		},
		pick: func(toks []slackclient.Token) ([]slackclient.Token, error) {
			if len(toks) != 2 {
				t.Errorf("picker got %d tokens, want 2", len(toks))
			}
			return toks[:1], nil
		},
		save: func(tok slackclient.Token) error { saved = append(saved, tok); return nil },
		logf: func(string, ...any) {},
	}
	if err := flow.run(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	if gotCfg.Port != 1234 || len(saved) != 1 {
		t.Fatalf("cfg=%+v saved=%+v", gotCfg, saved)
	}
	if saved[0].TeamID != "ACME" || saved[0].AccessToken != "xoxc-ACME" || saved[0].Source != slackclient.TokenSourceLogin || saved[0].Cookie != "xoxd-live%2F" || saved[0].UserID != "U-ACME" {
		t.Errorf("saved = %+v", saved[0])
	}
	if authCalls != 3 {
		t.Errorf("auth calls = %d, want 3 (one refused push + two tokens)", authCalls)
	}
}

// A cookie-only extension push is not enough on modern Slack; the flow keeps
// waiting and tells the user to open a workspace so Slack writes localConfig.
func TestLoginFlowWaitsForWorkspaceToken(t *testing.T) {
	st := newOnboardingStyles()
	saved := []slackclient.Token{}
	authCalls := 0
	var logs []string
	flow := loginFlow{
		st: st,
		prepare: func() (browserbridge.Config, browserbridge.ExtensionPaths, bool, error) {
			return browserbridge.Config{Port: 1234, Secret: "s"}, browserbridge.ExtensionPaths{}, false, nil
		},
		wait: func(_ context.Context, _ browserbridge.Config, accept func(browserbridge.Session) (bool, error)) error {
			done, err := accept(browserbridge.Session{Cookie: "xoxd-live"})
			if err != nil {
				return err
			}
			if done {
				t.Error("cookie-only session accepted")
			}
			done, err = accept(browserbridge.Session{
				Cookie: "xoxd-live",
				Tokens: map[string]string{"T1": "xoxc-ACME"},
			})
			if err != nil {
				return err
			}
			if !done {
				t.Error("session with token not accepted")
			}
			return nil
		},
		scrape: func(context.Context, string) ([]string, error) { return []string{"acme"}, nil },
		auth: func(token, cookie string) (slackclient.Token, error) {
			authCalls++
			return fakeAuth(token, cookie)
		},
		save: func(tok slackclient.Token) error { saved = append(saved, tok); return nil },
		logf: func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) },
	}
	if err := flow.run(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	if authCalls != 1 || len(saved) != 1 || saved[0].TeamID != "ACME" {
		t.Errorf("authCalls=%d saved=%+v", authCalls, saved)
	}
	if len(logs) == 0 || !strings.Contains(logs[0], "acme") {
		t.Errorf("logs = %v, want a hint naming the workspace", logs)
	}
}

// When every workspace token in a push is refused, the flow keeps waiting for
// another push instead of failing.
func TestLoginFlowRetriesRefusedTokens(t *testing.T) {
	saved := []slackclient.Token{}
	flow := loginFlow{
		st: newOnboardingStyles(),
		prepare: func() (browserbridge.Config, browserbridge.ExtensionPaths, bool, error) {
			return browserbridge.Config{Port: 1234, Secret: "s"}, browserbridge.ExtensionPaths{}, false, nil
		},
		wait: func(_ context.Context, _ browserbridge.Config, accept func(browserbridge.Session) (bool, error)) error {
			done, err := accept(browserbridge.Session{Cookie: "xoxd-live", Tokens: map[string]string{"T1": "xoxc-bad"}})
			if err != nil || done {
				t.Errorf("bad token accept = %v, %v, want waiting", done, err)
			}
			done, err = accept(browserbridge.Session{Cookie: "xoxd-live", Tokens: map[string]string{"T1": "xoxc-ACME"}})
			if err != nil || !done {
				t.Errorf("good token accept = %v, %v, want done", done, err)
			}
			return nil
		},
		scrape: func(context.Context, string) ([]string, error) { return []string{"acme"}, nil },
		auth: func(token, cookie string) (slackclient.Token, error) {
			if token == "xoxc-bad" {
				return slackclient.Token{}, errors.New("invalid_auth")
			}
			return fakeAuth(token, cookie)
		},
		save: func(tok slackclient.Token) error { saved = append(saved, tok); return nil },
		logf: func(string, ...any) {},
	}
	if err := flow.run(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(saved) != 1 || saved[0].TeamID != "ACME" {
		t.Errorf("saved = %+v", saved)
	}
}
