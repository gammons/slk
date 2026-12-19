// Package slacklogin signs in to Slack through a real browser window that
// slk drives, and reads the resulting session (the `d` cookie and the per-team
// xoxc tokens) from slk's own persistent browser profile. It is the
// counterpart of internal/slackdesktop, which reads the same two values from
// the Slack desktop app's on-disk state: no desktop app is needed here.
//
// The user does the sign-in (SSO, 2FA) in the window; slk never sees a
// password. Because the profile persists, a later Harvest can usually renew
// the credentials without any window at all.
package slacklogin

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// ErrNoBrowser means no Chromium-family browser was found to drive.
var ErrNoBrowser = errors.New("no Chromium-family browser found")

// browserCandidates are tried in order, as names on PATH or absolute paths.
var browserCandidates = []string{
	"google-chrome-stable",
	"google-chrome",
	"chromium",
	"chromium-browser",
	"brave-browser",
	"brave",
	"microsoft-edge-stable",
	"microsoft-edge",
	"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
	"/Applications/Chromium.app/Contents/MacOS/Chromium",
	"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
	"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
}

// FindBrowser returns the browser to drive: $SLK_BROWSER when set, else the
// first of browserCandidates that exists.
func FindBrowser() (string, error) {
	return findBrowser(os.Getenv, exec.LookPath)
}

func findBrowser(getenv func(string) string, lookPath func(string) (string, error)) (string, error) {
	if p := getenv("SLK_BROWSER"); p != "" {
		resolved, err := lookPath(p)
		if err != nil {
			return "", fmt.Errorf("SLK_BROWSER=%q: %w", p, err)
		}
		return resolved, nil
	}
	for _, name := range browserCandidates {
		if p, err := lookPath(name); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("%w (looked for %s; set SLK_BROWSER to its path)",
		ErrNoBrowser, strings.Join(browserCandidates[:8], ", "))
}
