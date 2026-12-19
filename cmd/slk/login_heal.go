package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"

	"charm.land/huh/v2"
	"golang.org/x/term"

	slackclient "github.com/gammons/slk/internal/slack"
	"github.com/gammons/slk/internal/slacklogin"
)

// loginHealer renews login-sourced tokens whose Slack session has expired,
// before the TUI starts. For each dead one it tries, in order: the session
// still in slk's browser profile, read with no window (Harvest); then, on a
// terminal and if the user agrees, a sign-in window (Login). A token it
// cannot renew is left as is, and connecting it fails as before.
//
// Every effect is injected, so the order of attempts is testable without a
// browser or Slack.
type loginHealer struct {
	// check validates a token (auth.test).
	check func(slackclient.Token) error
	// harvest reads the profile's session with no window.
	harvest func() (slacklogin.Session, error)
	// login opens the sign-in window; nil when nobody is there to use it.
	login func() (slacklogin.Session, error)
	// ask asks whether to open the sign-in window for a workspace.
	ask func(teamName string) bool
	// mint makes an xoxc from the cookie when the session holds none.
	mint minter
	// auth validates a renewed pair and returns the token to save.
	auth func(token, cookie string) (slackclient.Token, error)
	save func(slackclient.Token) error
	logf func(format string, args ...any)
}

// sessionOnce runs a session source at most once per startup.
type sessionOnce struct {
	done bool
	s    slacklogin.Session
	err  error
}

func (o *sessionOnce) get(f func() (slacklogin.Session, error)) (slacklogin.Session, error) {
	if !o.done {
		o.s, o.err = f()
		o.done = true
	}
	return o.s, o.err
}

// sessionDead reports whether a check error means Slack ended the session,
// as opposed to the network failing (offline must not open a window).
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
	var harvested, loggedIn sessionOnce
	for i := range out {
		if out[i].Source != slackclient.TokenSourceLogin {
			continue
		}
		err := h.check(out[i])
		if !sessionDead(err) {
			continue
		}
		h.logf("login: %s: session expired (%v)", out[i].TeamName, err)

		if s, err := harvested.get(h.harvest); err == nil {
			if tok, ok := h.renew(ctx, out[i], s); ok {
				out[i] = tok
				continue
			}
		} else {
			h.logf("login: reading the browser profile: %v", err)
		}

		if h.login == nil {
			continue
		}
		// One window serves every workspace: ask only before opening it.
		if !loggedIn.done && !h.ask(out[i].TeamName) {
			continue
		}
		s, err := loggedIn.get(h.login)
		if err != nil {
			h.logf("login: sign-in window: %v", err)
			continue
		}
		if tok, ok := h.renew(ctx, out[i], s); ok {
			out[i] = tok
		}
	}
	return out
}

// renew builds old's workspace a new token from session s, checks it, and
// saves it. The renewed token must be for the same team.
func (h loginHealer) renew(ctx context.Context, old slackclient.Token, s slacklogin.Session) (slackclient.Token, bool) {
	if s.Cookie == "" {
		return old, false
	}
	cookie := encodeCookie(s.Cookie)
	xoxc := s.Tokens[old.TeamID]
	if xoxc == "" {
		if old.Domain == "" {
			return old, false
		}
		m, err := h.mint(ctx, old.Domain, cookie)
		if err != nil {
			h.logf("login: %s: mint: %v", old.TeamName, err)
			return old, false
		}
		xoxc = m
	}
	tok, err := h.auth(xoxc, cookie)
	if err != nil {
		h.logf("login: %s: renewed session refused: %v", old.TeamName, err)
		return old, false
	}
	if tok.TeamID != old.TeamID {
		h.logf("login: %s: session is for team %s, not %s", old.TeamName, tok.TeamID, old.TeamID)
		return old, false
	}
	tok.Source = slackclient.TokenSourceLogin
	if err := h.save(tok); err != nil {
		h.logf("login: %s: save failed: %v", old.TeamName, err)
	}
	h.logf("login: %s: session renewed", tok.TeamName)
	return tok, true
}

// healLoginTokens is the startup step, wired to the real browser, Slack and
// terminal.
func healLoginTokens(ctx context.Context, tokens []slackclient.Token, tokenStore *slackclient.TokenStore) []slackclient.Token {
	hasLogin := false
	hintDomains := []string{}
	for _, t := range tokens {
		if t.Source != slackclient.TokenSourceLogin {
			continue
		}
		hasLogin = true
		if t.Domain != "" {
			hintDomains = append(hintDomains, t.Domain)
		}
	}
	if !hasLogin {
		return tokens
	}
	h := loginHealer{
		check: func(t slackclient.Token) error {
			return slackclient.NewClient(t.AccessToken, t.Cookie).Connect(ctx)
		},
		harvest: func() (slacklogin.Session, error) {
			opts, err := loginOptions()
			if err != nil {
				return slacklogin.Session{}, err
			}
			// The expired workspaces' own domains: booting them must not
			// depend on the launcher page naming them.
			opts.Domains = hintDomains
			return slacklogin.Harvest(ctx, opts)
		},
		ask:  askSignInAgain,
		mint: slackclient.MintToken,
		auth: authBrowserSession,
		save: tokenStore.Save,
		logf: log.Printf,
	}
	if term.IsTerminal(int(os.Stdin.Fd())) {
		h.login = func() (slacklogin.Session, error) {
			opts, err := loginOptions()
			if err != nil {
				fmt.Fprintf(os.Stderr, "slk: %v\n", err)
				return slacklogin.Session{}, err
			}
			fmt.Println(loginSteps)
			fmt.Println()
			fmt.Println("Waiting for you to sign in in the browser window...")
			opts.Log = func(f string, a ...any) { fmt.Println("  " + fmt.Sprintf(f, a...)) }
			s, err := slacklogin.Login(ctx, opts)
			if err != nil {
				fmt.Fprintf(os.Stderr, "slk: sign-in failed: %v\n", err)
			}
			return s, err
		}
	}
	return h.heal(ctx, tokens)
}

// askSignInAgain asks whether to open the sign-in window; no when the form
// cannot run.
func askSignInAgain(teamName string) bool {
	yes := true
	confirm := huh.NewConfirm().
		Title(fmt.Sprintf("Slack signed out %s. Sign in again in a browser window?", teamName)).
		Affirmative("Yes").
		Negative("No").
		Value(&yes)
	if err := huh.NewForm(huh.NewGroup(confirm)).WithTheme(huh.ThemeFunc(huh.ThemeDracula)).Run(); err != nil {
		return false
	}
	return yes
}
