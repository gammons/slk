package slacklogin

import (
	"errors"
	"os/exec"
	"testing"
)

func lookIn(found map[string]string) func(string) (string, error) {
	return func(name string) (string, error) {
		if p, ok := found[name]; ok {
			return p, nil
		}
		return "", exec.ErrNotFound
	}
}

func TestFindBrowser(t *testing.T) {
	noEnv := func(string) string { return "" }

	got, err := findBrowser(noEnv, lookIn(map[string]string{
		"chromium":      "/usr/bin/chromium",
		"brave-browser": "/usr/bin/brave-browser",
	}))
	if err != nil || got != "/usr/bin/chromium" {
		t.Errorf("first candidate: got %q, %v; want /usr/bin/chromium", got, err)
	}

	if _, err := findBrowser(noEnv, lookIn(nil)); !errors.Is(err, ErrNoBrowser) {
		t.Errorf("nothing installed: err = %v, want ErrNoBrowser", err)
	}

	env := func(k string) string {
		if k == "SLK_BROWSER" {
			return "/opt/vivaldi"
		}
		return ""
	}
	got, err = findBrowser(env, lookIn(map[string]string{
		"/opt/vivaldi": "/opt/vivaldi",
		"chromium":     "/usr/bin/chromium",
	}))
	if err != nil || got != "/opt/vivaldi" {
		t.Errorf("SLK_BROWSER wins: got %q, %v", got, err)
	}
	// A wrong SLK_BROWSER is an error, not a silent fall-back.
	if _, err := findBrowser(env, lookIn(map[string]string{"chromium": "/usr/bin/chromium"})); err == nil {
		t.Error("missing SLK_BROWSER must be an error")
	}
}

func TestDCookie(t *testing.T) {
	cases := []struct {
		name string
		in   []cookie
		want string
	}{
		{"none", nil, ""},
		{"slack d", []cookie{{"b", "x", ".slack.com"}, {"d", "xoxd-abc", ".slack.com"}}, "xoxd-abc"},
		{"bare domain", []cookie{{"d", "xoxd-abc", "slack.com"}}, "xoxd-abc"},
		{"other site", []cookie{{"d", "xoxd-abc", ".example.com"}}, ""},
		{"not a session", []cookie{{"d", "something", ".slack.com"}}, ""},
		{"d-s is not d", []cookie{{"d-s", "xoxd-abc", ".slack.com"}}, ""},
	}
	for _, c := range cases {
		if got := dCookie(c.in); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSessionComplete(t *testing.T) {
	// The cookie is the gate: with it, the caller resolves the rest over
	// HTTP. Tokens and domains are opportunistic bonuses.
	if (Session{}).Complete() {
		t.Error("nothing is not complete")
	}
	if !(Session{Cookie: "xoxd-a"}).Complete() {
		t.Error("a cookie alone is complete")
	}
}
