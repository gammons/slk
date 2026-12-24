package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/gammons/slk/internal/browserbridge"
	slackclient "github.com/gammons/slk/internal/slack"
)

const (
	slackAppURL        = "https://app.slack.com/"
	defaultSessionWait = 5 * time.Minute
)

var errBridgeTimeout = errors.New("timed out waiting for a Slack session from the browser")

// browserBridgeConfigPath is where slk keeps the shared secret that pairs it
// with the browser extension. It is owner-only, like the token files.
func browserBridgeConfigPath() string { return filepath.Join(xdgData(), "browser-bridge.json") }

// browserExtensionDir is where slk writes the embedded extension files for
// the user to load in Chrome or Firefox.
func browserExtensionDir() string { return filepath.Join(xdgData(), "browser-extension") }

// prepareBrowserBridge ensures a pairing secret exists and the extension
// files are present. setup is true when either was created for the first
// time, so the caller should print the install/pairing instructions.
func prepareBrowserBridge() (cfg browserbridge.Config, paths browserbridge.ExtensionPaths, setup bool, err error) {
	cfg, created, err := browserbridge.Ensure(browserBridgeConfigPath())
	if err != nil {
		return browserbridge.Config{}, browserbridge.ExtensionPaths{}, false, err
	}
	extDir := browserExtensionDir()
	hadChrome := fileExists(filepath.Join(extDir, "chrome", "manifest.json"))
	hadFirefox := fileExists(filepath.Join(extDir, "firefox", "manifest.json"))
	paths, err = browserbridge.InstallExtension(extDir)
	if err != nil {
		return browserbridge.Config{}, browserbridge.ExtensionPaths{}, false, err
	}
	return cfg, paths, created || !hadChrome || !hadFirefox, nil
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// printBrowserBridgeSetup shows how to load the extension and the pairing
// code it needs. The secret is as sensitive as the session it protects.
func printBrowserBridgeSetup(st onboardingStyles, cfg browserbridge.Config, paths browserbridge.ExtensionPaths) {
	fmt.Println(st.step.Render("  Browser sign-in setup"))
	fmt.Println(st.dim.Render("  slk uses a small self-built browser extension to read Slack's session"))
	fmt.Println(st.dim.Render("  cookie and workspace tokens from your normal browser. It is loaded"))
	fmt.Println(st.dim.Render("  locally and is not published to a browser store. Load it once:"))
	fmt.Println("    Chrome/Chromium: " + paths.Chrome)
	fmt.Println(st.dim.Render("      chrome://extensions -> Developer mode -> Load unpacked"))
	fmt.Println("    Firefox: " + paths.Firefox + "/manifest.json")
	fmt.Println(st.dim.Render("      about:debugging -> This Firefox -> Load Temporary Add-on"))
	fmt.Println("  Pairing code: " + cfg.Secret)
	fmt.Println(st.dim.Render("  Open the extension's popup and paste the pairing code."))
	fmt.Println(st.dim.Render("  After updating slk, rerun this command and reload the extension."))
	fmt.Println()
}

// browserExtensionCommand is slk --browser-extension: materialize the embedded
// extension and show its install and pairing instructions.
func browserExtensionCommand() error {
	st := newOnboardingStyles()
	cfg, paths, _, err := prepareBrowserBridge()
	if err != nil {
		fmt.Println(st.errorText.Render("  " + err.Error()))
		return err
	}
	fmt.Println()
	fmt.Println(st.title.Render("slk -- Browser Extension"))
	printBrowserBridgeSetup(st, cfg, paths)
	return nil
}

// waitForBridgeSession starts the loopback listener, opens Slack in the
// default browser, and feeds each session the paired extension sends to
// accept. The cookie is normalized to its URL-encoded form first. accept
// returns done=true when the session was enough, or an error to stop waiting.
// The listener is closed when waiting ends.
func waitForBridgeSession(
	ctx context.Context,
	cfg browserbridge.Config,
	open func(string) error,
	timeout time.Duration,
	logf func(string, ...any),
	accept func(session browserbridge.Session) (done bool, err error),
) error {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	srv, err := browserbridge.Listen(cfg.Port, cfg.Secret)
	if err != nil {
		return err
	}
	defer srv.Close()

	logf("Waiting for Slack's session from the browser extension...")
	if open != nil {
		if err := open(slackAppURL); err != nil {
			logf("Open %s in your browser to sign in (%v)", slackAppURL, err)
		}
	}
	if timeout <= 0 {
		timeout = defaultSessionWait
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return errBridgeTimeout
		case sess := <-srv.Sessions():
			sess.Cookie = encodeCookie(sess.Cookie)
			done, err := accept(sess)
			if err != nil {
				return err
			}
			if done {
				return nil
			}
		}
	}
}

// mintWorkspaceTokens mints and validates one token for each workspace
// domain using a fresh browser `d` cookie. Failures stay per workspace so one
// broken workspace does not stop the others; the source is stamped on every
// token so desktop re-minting leaves it alone.
func mintWorkspaceTokens(
	ctx context.Context,
	cookie string,
	domains []string,
	mint minter,
	auth func(token, cookie string) (slackclient.Token, error),
	source string,
) ([]slackclient.Token, map[string]error) {
	cookie = encodeCookie(cookie)
	toks := []slackclient.Token{}
	failed := map[string]error{}
	seen := map[string]bool{}
	for _, d := range domains {
		if mint == nil {
			failed[d] = errors.New("no token minting available")
			continue
		}
		xoxc, err := mint(ctx, d, cookie)
		if err != nil {
			failed[d] = err
			continue
		}
		tok, err := auth(xoxc, cookie)
		if err != nil {
			failed[d] = err
			continue
		}
		if seen[tok.TeamID] {
			continue
		}
		seen[tok.TeamID] = true
		tok.Cookie = cookie
		tok.Source = source
		toks = append(toks, tok)
	}
	sortTokens(toks)
	return toks, failed
}

func sortTokens(toks []slackclient.Token) {
	sort.SliceStable(toks, func(i, j int) bool { return toks[i].TeamID < toks[j].TeamID })
}
