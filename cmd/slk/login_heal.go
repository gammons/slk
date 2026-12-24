package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"

	"charm.land/huh/v2"
	"golang.org/x/term"

	"github.com/gammons/slk/internal/browserbridge"
	slackclient "github.com/gammons/slk/internal/slack"
)

// loginHealer renews self-managed (browser-source) tokens whose Slack session
// has expired, before the TUI starts. First it mints a fresh xoxc from the
// `d` cookie already saved with the token — usually silent and browser-free.
// If Slack ended the session itself, it asks once (on a terminal) to open the
// user's normal browser; the paired browser extension posts the new cookie to
// slk's loopback listener, and every expired workspace is renewed from it.
//
// Every effect is injected, so the order of attempts is testable without a
// browser, a listener, or Slack.
type loginHealer struct {
	// check validates a token (auth.test) and returns the authenticated
	// user's Slack ID.
	check func(slackclient.Token) (string, error)
	// mint makes an xoxc from a d cookie.
	mint minter
	// auth validates a renewed pair and returns the token to save.
	auth func(token, cookie string) (slackclient.Token, error)
	// ask asks whether to open the browser to sign in again.
	ask func(teamName string) bool
	// confirmReplace asks before replacing a session whose user identity
	// cannot be verified. nil refuses, so a non-interactive startup never
	// swaps accounts silently.
	confirmReplace func(old, renewed slackclient.Token) bool
	// request opens Slack in the browser and feeds fresh sessions from the
	// extension to accept until it reports done. nil when interactive
	// renewal is unavailable.
	request func(ctx context.Context, accept func(browserbridge.Session) (bool, error)) error
	save    func(slackclient.Token) error
	logf    func(format string, args ...any)
}

// sessionDead reports whether a check error means Slack ended the session,
// as opposed to the network failing (offline must not open a browser).
func sessionDead(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	for _, code := range []string{"invalid_auth", "not_authed", "token_revoked", "token_expired", "account_inactive"} {
		if strings.Contains(msg, code) {
			return true
		}
	}
	return false
}

func (h loginHealer) heal(ctx context.Context, tokens []slackclient.Token) []slackclient.Token {
	out := make([]slackclient.Token, len(tokens))
	copy(out, tokens)
	var pending []int
	for i := range out {
		if !out[i].SelfManaged() {
			continue
		}
		userID, err := h.check(out[i])
		if err == nil {
			// Backfill the user identity for tokens saved before it was
			// recorded, so a later renewal can verify the account.
			if out[i].UserID == "" && userID != "" {
				out[i].UserID = userID
				if h.save != nil {
					if saveErr := h.save(out[i]); saveErr != nil {
						h.logf("login: %s: saving user identity failed: %v", out[i].TeamName, saveErr)
					}
				}
			}
			continue
		}
		if !sessionDead(err) {
			continue
		}
		h.logf("login: %s: session expired (%v)", out[i].TeamName, err)
		switch h.renew(ctx, &out[i], out[i].Cookie) {
		case renewRetry:
			pending = append(pending, i)
		case renewDone, renewStop:
			// Renewed now, or stopped for this startup (the user declined
			// replacing the account, or its identity could not be confirmed).
		}
	}
	if len(pending) == 0 {
		return out
	}
	if h.request == nil {
		h.logf("login: %s: session ended; run slk --add-workspace --login or slk --add-workspace --browser", out[pending[0]].TeamName)
		return out
	}
	if h.ask != nil && !h.ask(out[pending[0]].TeamName) {
		return out
	}

	settled := make([]bool, len(pending))
	remaining := len(pending)
	err := h.request(ctx, func(session browserbridge.Session) (bool, error) {
		for j, idx := range pending {
			if settled[j] {
				continue
			}
			if h.renewFromSession(ctx, &out[idx], session) != renewRetry {
				settled[j] = true
				remaining--
			}
		}
		return remaining == 0, nil
	})
	if err != nil {
		h.logf("login: browser sign-in: %v", err)
	}
	return out
}

// renewOutcome says what a renewal attempt did to a workspace.
type renewOutcome int

const (
	// renewRetry means another browser session or cookie may succeed.
	renewRetry renewOutcome = iota
	// renewDone means the token was renewed and saved.
	renewDone
	// renewStop means do not keep waiting for this workspace this startup:
	// the user declined replacing the account, or its identity could not be
	// confirmed non-interactively.
	renewStop
)

// renewFromSession replaces old's credentials using what the extension read
// from the browser: the workspace's xoxc token for old's team plus the fresh
// d cookie. If the token map has no entry for this workspace (or the token is
// refused), a fresh, different cookie still falls back to page-scrape minting
// for older workspaces. The renewed token must be for the same team and keeps
// old's source.
func (h loginHealer) renewFromSession(ctx context.Context, old *slackclient.Token, session browserbridge.Session) renewOutcome {
	cookie := encodeCookie(session.Cookie)
	if xoxc := session.Tokens[old.TeamID]; xoxc != "" {
		tok, err := h.auth(xoxc, cookie)
		switch {
		case err != nil:
			h.logf("login: %s: workspace token refused: %v", old.TeamName, err)
		case tok.TeamID != old.TeamID:
			h.logf("login: %s: session is for team %s, not %s", old.TeamName, tok.TeamID, old.TeamID)
		default:
			if outcome := h.sameAccount(*old, tok); outcome != renewDone {
				return outcome
			}
			return h.adopt(old, tok, xoxc, cookie)
		}
	}
	// A dead saved cookie was already tried; only a genuinely new cookie is
	// worth a page-scrape mint.
	if cookie != "" && cookie != encodeCookie(old.Cookie) {
		return h.renew(ctx, old, cookie)
	}
	return renewRetry
}

// renew replaces old's credentials using a d cookie: mint a fresh xoxc for
// the workspace and validate it. The renewed token must be for the same team,
// and keeps old's source.
func (h loginHealer) renew(ctx context.Context, old *slackclient.Token, cookie string) renewOutcome {
	cookie = encodeCookie(cookie)
	if cookie == "" || old.Domain == "" || h.mint == nil {
		return renewRetry
	}
	xoxc, err := h.mint(ctx, old.Domain, cookie)
	if err != nil {
		h.logf("login: %s: mint: %v", old.TeamName, err)
		return renewRetry
	}
	tok, err := h.auth(xoxc, cookie)
	if err != nil {
		h.logf("login: %s: renewed session refused: %v", old.TeamName, err)
		return renewRetry
	}
	if tok.TeamID != old.TeamID {
		h.logf("login: %s: session is for team %s, not %s", old.TeamName, tok.TeamID, old.TeamID)
		return renewRetry
	}
	if outcome := h.sameAccount(*old, tok); outcome != renewDone {
		return outcome
	}
	return h.adopt(old, tok, xoxc, cookie)
}

// sameAccount refuses a renewal for a different Slack user, so a browser
// signed in as another member of the same workspace cannot silently replace
// the saved account. If either side lacks an auth.test user ID, ask
// explicitly; without an interactive confirmation, refuse. A declined or
// unconfirmable replacement stops retrying this workspace for this startup.
func (h loginHealer) sameAccount(old, renewed slackclient.Token) renewOutcome {
	if old.UserID != "" && renewed.UserID != "" {
		if old.UserID == renewed.UserID {
			return renewDone
		}
		h.logf("login: %s: renewed session belongs to user %s, not %s; keeping the saved account", old.TeamName, renewed.UserID, old.UserID)
		return renewRetry
	}
	if h.confirmReplace == nil {
		h.logf("login: %s: cannot verify the renewed session belongs to the same user; keeping the saved account", old.TeamName)
		return renewStop
	}
	if h.confirmReplace(old, renewed) {
		return renewDone
	}
	h.logf("login: %s: renewal declined; keeping the saved account", old.TeamName)
	return renewStop
}

// adopt saves a validated renewed token in place, preserving old's source.
func (h loginHealer) adopt(old *slackclient.Token, tok slackclient.Token, xoxc, cookie string) renewOutcome {
	tok.AccessToken = xoxc
	tok.Source = old.Source
	tok.Cookie = cookie
	if err := h.save(tok); err != nil {
		h.logf("login: %s: save failed: %v", old.TeamName, err)
	}
	h.logf("login: %s: session renewed", tok.TeamName)
	*old = tok
	return renewDone
}

// healLoginTokens is the startup step, wired to the real browser bridge,
// Slack and terminal.
func healLoginTokens(ctx context.Context, tokens []slackclient.Token, tokenStore *slackclient.TokenStore) []slackclient.Token {
	hasSelfManaged := false
	for _, t := range tokens {
		if t.SelfManaged() {
			hasSelfManaged = true
			break
		}
	}
	if !hasSelfManaged {
		return tokens
	}
	h := loginHealer{
		check: func(t slackclient.Token) (string, error) {
			cctx, cancel := context.WithTimeout(ctx, slackAuthTimeout)
			defer cancel()
			c := slackclient.NewClient(t.AccessToken, t.Cookie)
			if err := c.Connect(cctx); err != nil {
				return "", err
			}
			return c.UserID(), nil
		},
		mint: slackclient.MintToken,
		auth: authBrowserSession,
		save: tokenStore.Save,
		logf: log.Printf,
	}
	if term.IsTerminal(int(os.Stdin.Fd())) {
		h.confirmReplace = askReplaceAccount
		if cfg, err := browserbridge.Load(browserBridgeConfigPath()); err == nil {
			h.ask = askSignInAgain
			h.request = func(ctx context.Context, accept func(browserbridge.Session) (bool, error)) error {
				return waitForBridgeSession(ctx, cfg, launchOS, defaultSessionWait, log.Printf, accept)
			}
		}
	}
	return h.heal(ctx, tokens)
}

// askReplaceAccount asks explicitly before a renewal whose Slack user cannot
// be matched to the saved session. Defaults to no.
func askReplaceAccount(old, renewed slackclient.Token) bool {
	saved := old.UserID
	if saved == "" {
		saved = "unknown"
	}
	next := renewed.UserID
	if next == "" {
		next = "unknown"
	}
	yes := false
	confirm := huh.NewConfirm().
		Title(fmt.Sprintf("Replace the saved Slack session for %s (user %s) with the session for user %s?", old.TeamName, saved, next)).
		Affirmative("Yes").
		Negative("No").
		Value(&yes)
	if err := huh.NewForm(huh.NewGroup(confirm)).WithTheme(huh.ThemeFunc(huh.ThemeDracula)).Run(); err != nil {
		return false
	}
	return yes
}

// askSignInAgain asks whether to open the user's browser for a fresh session;
// no when the form cannot run.
func askSignInAgain(teamName string) bool {
	yes := true
	confirm := huh.NewConfirm().
		Title(fmt.Sprintf("Slack signed out %s. Open your browser to sign in again?", teamName)).
		Affirmative("Yes").
		Negative("No").
		Value(&yes)
	if err := huh.NewForm(huh.NewGroup(confirm)).WithTheme(huh.ThemeFunc(huh.ThemeDracula)).Run(); err != nil {
		return false
	}
	return yes
}
