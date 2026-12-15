package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	slackclient "github.com/gammons/slk/internal/slack"
	"github.com/gammons/slk/internal/slacklogin"
)

// fakeAuth accepts "xoxc-<team>" and answers with that team.
func fakeAuth(token, cookie string) (slackclient.Token, error) {
	if !strings.HasPrefix(token, "xoxc-") {
		return slackclient.Token{}, errors.New("invalid_auth")
	}
	team := strings.TrimPrefix(token, "xoxc-")
	return slackclient.Token{AccessToken: token, Cookie: cookie, TeamID: team, TeamName: "Team " + team, Domain: strings.ToLower(team)}, nil
}

type healRec struct {
	harvests, logins, asks int
	checked                []string
	saved                  map[string]slackclient.Token
}

func newHealer(r *healRec, dead map[string]error, harvest, login func() (slacklogin.Session, error), answer bool) loginHealer {
	r.saved = map[string]slackclient.Token{}
	h := loginHealer{
		check: func(t slackclient.Token) error {
			r.checked = append(r.checked, t.TeamID)
			return dead[t.TeamID]
		},
		harvest: func() (slacklogin.Session, error) { r.harvests++; return harvest() },
		ask:     func(string) bool { r.asks++; return answer },
		mint: func(_ context.Context, domain, _ string) (string, error) {
			return "xoxc-" + strings.ToUpper(domain), nil
		},
		auth: fakeAuth,
		save: func(t slackclient.Token) error { r.saved[t.TeamID] = t; return nil },
		logf: func(string, ...any) {},
	}
	if login != nil {
		h.login = func() (slacklogin.Session, error) { r.logins++; return login() }
	}
	return h
}

func loginTok(team string) slackclient.Token {
	return slackclient.Token{AccessToken: "old", Cookie: "c-old", TeamID: team, TeamName: "Team " + team,
		Domain: strings.ToLower(team), Source: slackclient.TokenSourceLogin}
}

var errDead = errors.New("auth test failed: invalid_auth")

func noSession() (slacklogin.Session, error) { return slacklogin.Session{}, slacklogin.ErrNotSignedIn }

func TestHealLeavesLiveAndForeignTokensAlone(t *testing.T) {
	var r healRec
	desktop := slackclient.Token{AccessToken: "x", TeamID: "T2"}
	h := newHealer(&r, nil, noSession, noSession, true)
	out := h.heal(context.Background(), []slackclient.Token{loginTok("T1"), desktop})
	if out[0] != loginTok("T1") || out[1] != desktop {
		t.Errorf("tokens changed: %+v", out)
	}
	if len(r.checked) != 1 || r.checked[0] != "T1" {
		t.Errorf("checked %v, want only the login token", r.checked)
	}
	if r.harvests+r.logins+r.asks != 0 {
		t.Errorf("live token must not touch the browser: %+v", r)
	}
}

// Offline is not signed out: no browser, no prompt.
func TestHealIgnoresNetworkErrors(t *testing.T) {
	var r healRec
	h := newHealer(&r, map[string]error{"T1": errors.New("dial tcp: no route to host")}, noSession, noSession, true)
	out := h.heal(context.Background(), []slackclient.Token{loginTok("T1")})
	if out[0] != loginTok("T1") || r.harvests+r.logins+r.asks != 0 {
		t.Errorf("network error treated as expiry: %+v %+v", out[0], r)
	}
}

func TestHealRenewsFromProfileWithoutWindow(t *testing.T) {
	var r healRec
	harvest := func() (slacklogin.Session, error) {
		return slacklogin.Session{Cookie: "xoxd-new", Tokens: map[string]string{"T1": "xoxc-T1"}}, nil
	}
	h := newHealer(&r, map[string]error{"T1": errDead}, harvest, noSession, true)
	out := h.heal(context.Background(), []slackclient.Token{loginTok("T1")})
	if out[0].AccessToken != "xoxc-T1" || out[0].Cookie != "xoxd-new" || out[0].Source != slackclient.TokenSourceLogin {
		t.Errorf("not renewed: %+v", out[0])
	}
	if r.saved["T1"].AccessToken != "xoxc-T1" {
		t.Errorf("renewed token not saved: %+v", r.saved)
	}
	if r.asks+r.logins != 0 {
		t.Errorf("a live profile must not open a window: %+v", r)
	}
}

// A cookie with no token (the web client did not load headless) is minted.
func TestHealMintsFromCookieAlone(t *testing.T) {
	var r healRec
	harvest := func() (slacklogin.Session, error) { return slacklogin.Session{Cookie: "xoxd-new"}, nil }
	h := newHealer(&r, map[string]error{"T1": errDead}, harvest, noSession, true)
	out := h.heal(context.Background(), []slackclient.Token{loginTok("T1")})
	if out[0].AccessToken != "xoxc-T1" {
		t.Errorf("not minted: %+v", out[0])
	}
}

// One window, one question, for every expired workspace; the profile is read
// once.
func TestHealOpensOneWindowForAll(t *testing.T) {
	var r healRec
	login := func() (slacklogin.Session, error) {
		return slacklogin.Session{Cookie: "xoxd-new", Tokens: map[string]string{"T1": "xoxc-T1", "T2": "xoxc-T2"}}, nil
	}
	h := newHealer(&r, map[string]error{"T1": errDead, "T2": errDead}, noSession, login, true)
	out := h.heal(context.Background(), []slackclient.Token{loginTok("T1"), loginTok("T2")})
	if out[0].AccessToken != "xoxc-T1" || out[1].AccessToken != "xoxc-T2" {
		t.Errorf("not renewed: %+v", out)
	}
	if r.asks != 1 || r.logins != 1 || r.harvests != 1 {
		t.Errorf("asks=%d logins=%d harvests=%d, want 1 each", r.asks, r.logins, r.harvests)
	}
}

func TestHealRespectsNo(t *testing.T) {
	var r healRec
	h := newHealer(&r, map[string]error{"T1": errDead}, noSession, noSession, false)
	out := h.heal(context.Background(), []slackclient.Token{loginTok("T1")})
	if out[0] != loginTok("T1") || r.logins != 0 || len(r.saved) != 0 {
		t.Errorf("a no must leave everything alone: %+v %+v", out[0], r)
	}
}

// Not on a terminal: nobody to sign in, so never ask.
func TestHealNonInteractiveNeverAsks(t *testing.T) {
	var r healRec
	h := newHealer(&r, map[string]error{"T1": errDead}, noSession, nil, true)
	h.heal(context.Background(), []slackclient.Token{loginTok("T1")})
	if r.asks != 0 {
		t.Errorf("asked %d times without a terminal", r.asks)
	}
}

// A session signed in as another workspace must not overwrite this one.
func TestHealRefusesOtherTeam(t *testing.T) {
	var r healRec
	harvest := func() (slacklogin.Session, error) {
		return slacklogin.Session{Cookie: "xoxd-new", Tokens: map[string]string{"T1": "xoxc-T9"}}, nil
	}
	h := newHealer(&r, map[string]error{"T1": errDead}, harvest, nil, true)
	out := h.heal(context.Background(), []slackclient.Token{loginTok("T1")})
	if out[0] != loginTok("T1") || len(r.saved) != 0 {
		t.Errorf("other team's session accepted: %+v", out[0])
	}
}

func TestSessionTokens(t *testing.T) {
	s := slacklogin.Session{Cookie: "xoxd-a/b+c=", Tokens: map[string]string{"T2": "xoxc-T2", "T1": "xoxc-T1", "T3": "bad"}}
	toks, failed := sessionTokens(context.Background(), s, nil, fakeAuth, nil)
	if len(toks) != 2 || toks[0].TeamID != "T1" || toks[1].TeamID != "T2" {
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
	if _, ok := failed["T3"]; !ok || len(failed) != 1 {
		t.Errorf("failed = %v, want T3", failed)
	}
}

// When the web client stopped at its "Launching" interstitial the session
// carries no tokens, only the workspace domains its tabs showed: mint per
// domain and let auth name the team.
func TestSessionTokensMintsFromDomains(t *testing.T) {
	s := slacklogin.Session{Cookie: "xoxd-a", Domains: []string{"maruhub.enterprise", "other"}}
	mintDomains := []string{}
	mint := func(_ context.Context, domain, _ string) (string, error) {
		mintDomains = append(mintDomains, domain)
		return "xoxc-" + strings.ToUpper(domain), nil
	}
	toks, failed := sessionTokens(context.Background(), s, mint, fakeAuth, nil)
	if len(toks) != 2 || toks[0].TeamID != "MARUHUB.ENTERPRISE" || toks[1].TeamID != "OTHER" {
		t.Fatalf("tokens = %+v", toks)
	}
	if len(failed) != 0 {
		t.Errorf("failed = %v", failed)
	}
	for _, tok := range toks {
		if tok.Source != slackclient.TokenSourceLogin {
			t.Errorf("%s: source %q", tok.TeamID, tok.Source)
		}
	}
	// A mint failure is reported per domain, and the rest still land.
	s2 := slacklogin.Session{Cookie: "xoxd-a", Domains: []string{"broken", "good"}}
	mint2 := func(_ context.Context, domain, _ string) (string, error) {
		if domain == "broken" {
			return "", errors.New("mint token: api_token not found")
		}
		return "xoxc-" + strings.ToUpper(domain), nil
	}
	toks, failed = sessionTokens(context.Background(), s2, mint2, fakeAuth, nil)
	if len(toks) != 1 || toks[0].TeamID != "GOOD" {
		t.Fatalf("tokens = %+v", toks)
	}
	if len(failed) != 1 || failed["broken"] == nil {
		t.Errorf("failed = %v, want broken", failed)
	}
}

// When the browser gave neither tokens nor domains (the client never
// booted), slack.com's launcher page with the cookie names the workspaces.
func TestSessionTokensScrapesLauncher(t *testing.T) {
	s := slacklogin.Session{Cookie: "xoxd-a"}
	scraped := []string{}
	scrape := func(_ context.Context, cookie string) ([]string, error) {
		if cookie != "xoxd-a" {
			return nil, errors.New("unexpected cookie")
		}
		scraped = append(scraped, "maruhub")
		return []string{"maruhub"}, nil
	}
	toks, failed := sessionTokens(context.Background(), s,
		func(_ context.Context, domain, _ string) (string, error) {
			return "xoxc-" + strings.ToUpper(domain), nil
		},
		fakeAuth, scrape)
	if len(toks) != 1 || toks[0].TeamID != "MARUHUB" {
		t.Fatalf("tokens = %+v", toks)
	}
	if len(failed) != 0 || len(scraped) != 1 {
		t.Errorf("failed=%v scraped=%v", failed, scraped)
	}
	// A scrape error leaves nothing: the caller sees the failure.
	toks, failed = sessionTokens(context.Background(), s, nil, fakeAuth,
		func(context.Context, string) ([]string, error) { return nil, errors.New("status 503") })
	if len(toks) != 0 {
		t.Fatalf("tokens = %+v", toks)
	}
	if len(failed) != 0 {
		t.Errorf("failed = %v, want empty: the scrape error is not a per-workspace failure", failed)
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
