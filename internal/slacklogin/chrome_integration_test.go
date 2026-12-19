package slacklogin

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// TestHarvestEmptyProfile drives a real browser, headless, on a fresh
// profile: it must start, read cookies, and report that nobody is signed in.
// Opt-in (SLK_BROWSER_TEST=1), since CI has no browser.
func TestHarvestEmptyProfile(t *testing.T) {
	if os.Getenv("SLK_BROWSER_TEST") == "" {
		t.Skip("set SLK_BROWSER_TEST=1 to drive a real browser")
	}
	b, err := FindBrowser()
	if err != nil {
		t.Skip(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	_, err = Harvest(ctx, Options{Browser: b, ProfileDir: t.TempDir(), Timeout: 5 * time.Second})
	if !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("Harvest on an empty profile: err = %v, want ErrNotSignedIn", err)
	}
}

// TestLoginKeepsWindowOnLoadFailure drives a real browser at a URL that
// always fails to load: the flow must not die on the navigation error but
// retry, keep the window open, and end at the timeout. Opt-in
// (SLK_BROWSER_TEST=1), since CI has no browser.
func TestLoginKeepsWindowOnLoadFailure(t *testing.T) {
	if os.Getenv("SLK_BROWSER_TEST") == "" {
		t.Skip("set SLK_BROWSER_TEST=1 to drive a real browser")
	}
	b, err := FindBrowser()
	if err != nil {
		t.Skip(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var notes []string
	_, err = Login(ctx, Options{
		Browser:    b,
		ProfileDir: t.TempDir(),
		// Port 9 (discard) is closed: the navigation fails with a page
		// load error every time.
		StartURL: "http://127.0.0.1:9/",
		Timeout:  15 * time.Second,
		Log:      func(f string, a ...any) { notes = append(notes, f) },
	})
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("Login with an unloadable page: err = %v, want ErrTimeout", err)
	}
	var navs int
	for _, n := range notes {
		if strings.Contains(n, "could not load") {
			navs++
		}
	}
	if navs < navRetries {
		t.Errorf("page-load failure retried %d times in notes %q, want >= %d", navs, notes, navRetries)
	}
}
