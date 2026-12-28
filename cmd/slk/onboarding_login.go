package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"

	"charm.land/huh/v2"

	"github.com/gammons/slk/internal/browserbridge"
	slackclient "github.com/gammons/slk/internal/slack"
)

// The login flow uses the user's normal browser and its SSO session. A small
// browser extension reads Slack's HttpOnly `d` cookie and the xoxc workspace
// tokens Slack's web client keeps in localStorage (localConfig_v2), and hands
// them to slk over a loopback listener; slk validates them and saves the
// chosen workspaces. No browser is driven, and no Slack desktop app is needed.
// Tokens are saved with Source = TokenSourceLogin: remintTokens leaves them
// alone, and healLoginTokens renews them from the saved cookie or asks the
// browser for a fresh session when Slack ends the session.

const loginSteps = `slk opens Slack in your normal browser. Sign in there as usual
(SSO and 2FA stay in the browser); the slk browser extension hands the
session to slk. No Slack desktop app and no separate browser window.
If the browser focuses an existing Slack tab and nothing happens, open a
workspace there, then click the extension icon and choose "Send Slack session now".`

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

// loginFlow is the --login flow with all effects injected for tests.
type loginFlow struct {
	st      onboardingStyles
	prepare func() (browserbridge.Config, browserbridge.ExtensionPaths, bool, error)
	wait    func(ctx context.Context, cfg browserbridge.Config, accept func(browserbridge.Session) (bool, error)) error
	scrape  func(ctx context.Context, cookie string) ([]string, error)
	auth    func(token, cookie string) (slackclient.Token, error)
	pick    func([]slackclient.Token) ([]slackclient.Token, error)
	save    func(slackclient.Token) error
	logf    func(format string, args ...any)
}

func (f loginFlow) run(ctx context.Context) error {
	cfg, paths, setup, err := f.prepare()
	if err != nil {
		return err
	}
	if setup {
		printBrowserBridgeSetup(f.st, cfg, paths)
	}
	fmt.Println(loginSteps)
	fmt.Println()

	var toks []slackclient.Token
	accept := func(session browserbridge.Session) (bool, error) {
		ds, err := f.scrape(ctx, session.Cookie)
		if err != nil {
			return false, fmt.Errorf("checking the browser session: %w", err)
		}
		if len(ds) == 0 {
			if f.logf != nil {
				f.logf("The browser session is not signed in to Slack yet; waiting...")
			}
			return false, nil
		}
		if len(session.Tokens) == 0 {
			if f.logf != nil {
				example := ds[0]
				f.logf("Signed in, but Slack has not written a workspace token yet. Open %s.slack.com in the browser and click the extension's \"Send Slack session now\"; waiting...", example)
			}
			return false, nil
		}
		valid, failed := workspaceTokensFromSession(session, f.auth, slackclient.TokenSourceLogin)
		if len(valid) == 0 {
			if f.logf != nil {
				keys := make([]string, 0, len(failed))
				for id := range failed {
					keys = append(keys, id)
				}
				sort.Strings(keys)
				for _, id := range keys {
					f.logf("  %s: skipped (%v)", id, failed[id])
				}
				f.logf("Slack refused the browser's workspace session; waiting for a fresh one...")
			}
			return false, nil
		}
		toks = valid
		return true, nil
	}
	fmt.Println(f.st.step.Render("Waiting for your browser to share the Slack session..."))
	if err := f.wait(ctx, cfg, accept); err != nil {
		fmt.Println(f.st.errorText.Render("  Sign-in failed: " + err.Error()))
		return fmt.Errorf("sign-in: %w", err)
	}
	if len(toks) == 0 {
		return errors.New("no workspace in the browser session could be authenticated")
	}

	if len(toks) > 1 && f.pick != nil {
		if toks, err = f.pick(toks); err != nil {
			return err
		}
	}
	for _, tok := range toks {
		if err := f.save(tok); err != nil {
			return err
		}
	}

	fmt.Println()
	fmt.Println(f.st.success.Render(fmt.Sprintf("  %d workspace(s) added!", len(toks))))
	fmt.Println(f.st.dim.Render("  When Slack signs the session out, slk renews the saved session at startup;"))
	fmt.Println(f.st.dim.Render("  if Slack ended the session too, it opens your browser to sign in again."))
	fmt.Println(f.st.dim.Render("  Run ") + f.st.step.Render("slk") + f.st.dim.Render(" to start."))
	fmt.Println()
	return nil
}

// workspaceTokensFromSession validates the xoxc tokens the extension read from
// Slack's localStorage with the session's d cookie. Failures stay per team so
// one stale workspace does not discard the others; every saved token carries
// the source so desktop re-minting leaves it alone.
func workspaceTokensFromSession(
	session browserbridge.Session,
	auth func(token, cookie string) (slackclient.Token, error),
	source string,
) ([]slackclient.Token, map[string]error) {
	cookie := encodeCookie(session.Cookie)
	toks := []slackclient.Token{}
	failed := map[string]error{}
	seen := map[string]bool{}
	for teamID, xoxc := range session.Tokens {
		tok, err := auth(xoxc, cookie)
		if err != nil {
			failed[teamID] = err
			continue
		}
		if seen[tok.TeamID] {
			continue
		}
		seen[tok.TeamID] = true
		tok.AccessToken = xoxc
		tok.Cookie = cookie
		tok.Source = source
		toks = append(toks, tok)
	}
	sortTokens(toks)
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

// addWorkspaceFromLogin runs the browser-bridge login flow against the real
// extension bridge and Slack.
func addWorkspaceFromLogin(tokenStore *slackclient.TokenStore, st onboardingStyles) error {
	flow := loginFlow{
		st:      st,
		prepare: prepareBrowserBridge,
		wait: func(ctx context.Context, cfg browserbridge.Config, accept func(browserbridge.Session) (bool, error)) error {
			return waitForBridgeSession(ctx, cfg, launchOS, defaultSessionWait,
				func(f string, a ...any) { fmt.Println(st.dim.Render("  " + fmt.Sprintf(f, a...))) },
				accept)
		},
		scrape: slackclient.WorkspaceDomains,
		auth:   authBrowserSession,
		pick:   pickLoginTokens,
		save:   func(tok slackclient.Token) error { return saveWorkspace(tokenStore, tok, st) },
		logf:   func(f string, a ...any) { fmt.Println(st.dim.Render("  " + fmt.Sprintf(f, a...))) },
	}
	err := flow.run(context.Background())
	if errors.Is(err, errBridgeTimeout) {
		fmt.Println(st.dim.Render("  If the extension is not installed or paired, run: slk --browser-extension"))
		fmt.Println(st.dim.Render("  Or paste a browser session instead: slk --add-workspace --browser"))
	}
	return err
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
