package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"

	"charm.land/huh/v2"

	slackclient "github.com/gammons/slk/internal/slack"
	"github.com/gammons/slk/internal/slacklogin"
)

// The login flow signs workspaces in through a browser window slk drives
// (internal/slacklogin), on a browser profile of slk's own. The user signs in
// there as usual (SSO, 2FA); slk reads the d cookie and the web client's xoxc
// tokens once a workspace has loaded. Tokens are saved with Source =
// TokenSourceLogin: remintTokens leaves them alone, and healLoginTokens renews
// them from the same profile when Slack expires the session.

const loginSteps = `slk opens a browser window on Slack's sign-in page. Sign in there
(SSO and 2FA as usual); slk picks the session up once a workspace loads,
then closes the window. No Slack desktop app is needed.

The window uses slk's own browser profile, so signing in again later is
usually quicker, and often happens without a window at all.`

// loginProfileDir is slk's browser profile. It holds live Slack session
// cookies, so it lives with the token files and is created 0700.
func loginProfileDir() string { return filepath.Join(xdgData(), "browser-profile") }

// loginOptions finds the browser to drive and points it at slk's profile.
func loginOptions() (slacklogin.Options, error) {
	b, err := slacklogin.FindBrowser()
	if err != nil {
		return slacklogin.Options{}, err
	}
	return slacklogin.Options{Browser: b, ProfileDir: loginProfileDir()}, nil
}

// addWorkspaceMode reads the arguments of an --add-workspace run: whether to
// go to the browser-session (paste) flow or the driven-browser login flow.
func addWorkspaceMode(args []string) (browser, login bool, err error) {
	rest := make([]string, 0, len(args))
	for _, a := range args {
		if a == "--login" {
			login = true
			continue
		}
		rest = append(rest, a)
	}
	if !login {
		browser, err = addWorkspaceArgs(rest)
		return browser, false, err
	}
	if len(rest) == 0 {
		return false, false, errors.New("--login goes with --add-workspace: slk --add-workspace --login")
	}
	browser, err = addWorkspaceArgs(rest)
	if err != nil {
		return false, false, err
	}
	if browser {
		return false, false, errors.New("--login and --browser are two ways to sign in; pick one")
	}
	return false, true, nil
}

// sessionTokens turns a harvested session into the tokens to save. Primary:
// the team tokens the web client wrote while slk walked it through the
// workspaces. When there are fewer of those than the session names
// workspaces for (a client that would not boot), the remaining domains are
// minted from the cookie — the page-scrape older workspaces still answer.
// Either way every token is validated by auth, which also names the team;
// failures are reported in failed, not fatal — one dead workspace must not
// stop the others.
func sessionTokens(ctx context.Context, s slacklogin.Session, mint minter, auth func(token, cookie string) (slackclient.Token, error), scrape func(ctx context.Context, cookie string) ([]string, error)) ([]slackclient.Token, map[string]error) {
	cookie := encodeCookie(s.Cookie)
	if len(s.Tokens) == 0 && len(s.Domains) == 0 && scrape != nil {
		if ds, err := scrape(ctx, cookie); err == nil {
			s.Domains = ds
		}
	}
	toks := []slackclient.Token{}
	failed := map[string]error{}
	seen := map[string]bool{}
	add := func(key string, tok slackclient.Token, err error) {
		if err != nil {
			failed[key] = err
			return
		}
		if seen[tok.TeamID] {
			return
		}
		seen[tok.TeamID] = true
		tok.Source = slackclient.TokenSourceLogin
		toks = append(toks, tok)
	}
	ids := make([]string, 0, len(s.Tokens))
	for id := range s.Tokens {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		tok, err := auth(s.Tokens[id], cookie)
		add(id, tok, err)
	}
	if len(s.Tokens) >= len(s.Domains) {
		return toks, failed
	}
	// Fewer client tokens than workspaces: mint for every named domain
	// and keep the ones auth accepts that the tokens did not cover.
	for _, d := range s.Domains {
		if mint == nil {
			failed[d] = errors.New("no token minting available")
			continue
		}
		t, err := mint(ctx, d, cookie)
		if err != nil {
			failed[d] = err
			continue
		}
		tok, err := auth(t, cookie)
		add(d, tok, err)
	}
	return toks, failed
}

// addWorkspaceLogin is slk --add-workspace --login.
func addWorkspaceLogin() error {
	tokenStore := slackclient.NewTokenStore(filepath.Join(xdgData(), "tokens"))
	st := newOnboardingStyles()
	fmt.Println()
	fmt.Println(st.title.Render("slk -- Add Workspace"))
	return addWorkspaceFromLogin(tokenStore, st)
}

// addWorkspaceFromLogin runs the login flow against a real browser and Slack.
func addWorkspaceFromLogin(tokenStore *slackclient.TokenStore, st onboardingStyles) error {
	fmt.Println(loginSteps)
	fmt.Println()

	opts, err := loginOptions()
	if err != nil {
		fmt.Println(st.errorText.Render("  " + err.Error()))
		fmt.Println("  Without a browser to drive: slk --add-workspace --browser")
		return err
	}
	fmt.Println(st.step.Render("Waiting for you to sign in in the browser window..."))
	opts.Log = func(f string, a ...any) { fmt.Println("  " + fmt.Sprintf(f, a...)) }
	sess, err := slacklogin.Login(context.Background(), opts)
	if err != nil {
		fmt.Println(st.errorText.Render("  Sign-in failed: " + err.Error()))
		return fmt.Errorf("sign-in: %w", err)
	}

	fmt.Println(st.step.Render("Connecting..."))
	toks, failed := sessionTokens(context.Background(), sess, slackclient.MintToken, authBrowserSession, slackclient.WorkspaceDomains)
	for id, ferr := range failed {
		fmt.Println(st.dim.Render(fmt.Sprintf("  %s: skipped (%v)", id, ferr)))
	}
	if len(toks) == 0 {
		return errors.New("no workspace in the browser session could be authenticated")
	}
	if len(toks) > 1 {
		if toks, err = pickLoginTokens(toks); err != nil {
			return err
		}
	}
	for _, tok := range toks {
		if err := saveWorkspace(tokenStore, tok, st); err != nil {
			return err
		}
	}

	fmt.Println()
	fmt.Println(st.success.Render(fmt.Sprintf("  %d workspace(s) added!", len(toks))))
	fmt.Println(st.dim.Render("  When Slack signs the session out, slk renews it from its browser profile"))
	fmt.Println(st.dim.Render("  at startup, or offers to open the sign-in window again."))
	fmt.Println(st.dim.Render("  Run ") + st.step.Render("slk") + st.dim.Render(" to start."))
	fmt.Println()
	return nil
}

// pickLoginTokens lets the user choose which signed-in workspaces to add;
// all are selected by default.
func pickLoginTokens(toks []slackclient.Token) ([]slackclient.Token, error) {
	opts := make([]huh.Option[string], 0, len(toks))
	chosen := make([]string, 0, len(toks))
	for _, t := range toks {
		opts = append(opts, huh.NewOption(fmt.Sprintf("%s  (%s.slack.com)", t.TeamName, t.Domain), t.TeamID))
		chosen = append(chosen, t.TeamID)
	}
	rows := len(toks)
	if rows > 12 {
		rows = 12
	}
	form := huh.NewForm(huh.NewGroup(
		huh.NewMultiSelect[string]().
			Title("Workspaces to add").
			Description("All selected by default; space to toggle, enter to confirm.").
			Options(opts...).
			Value(&chosen).
			Height(rows + 4),
	)).WithTheme(huh.ThemeFunc(huh.ThemeDracula))
	if err := form.Run(); err != nil {
		return nil, fmt.Errorf("form cancelled")
	}
	keep := map[string]bool{}
	for _, id := range chosen {
		keep[id] = true
	}
	out := toks[:0:0]
	for _, t := range toks {
		if keep[t.TeamID] {
			out = append(out, t)
		}
	}
	return out, nil
}
