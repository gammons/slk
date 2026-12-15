package slacklogin

import (
	"context"
	"io"
	"net/http"
	"os"
	"regexp"
	"testing"
	"time"

	"github.com/chromedp/cdproto/storage"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
)

func keys(m map[string]bool) []string {
	out := []string{}
	for k := range m {
		out = append(out, k)
	}
	return out
}

// TestSessionDiagnostic reports what a session read sees on a browser
// profile: cookie, tokens, workspace domains, and the open tabs' URLs.
// Opt-in: SLK_BROWSER_TEST=1, and point SLK_BROWSER_PROFILE at the profile
// to inspect (a temp dir by default). Set SLK_BROWSER_HEADFUL=1 to watch it.
func TestSessionDiagnostic(t *testing.T) {
	if os.Getenv("SLK_BROWSER_TEST") == "" {
		t.Skip("set SLK_BROWSER_TEST=1 to drive a real browser")
	}
	b, err := FindBrowser()
	if err != nil {
		t.Skip(err)
	}
	dir := os.Getenv("SLK_BROWSER_PROFILE")
	if dir == "" {
		dir = t.TempDir()
	}
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(b),
		chromedp.UserDataDir(dir),
		chromedp.Flag("enable-automation", false),
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
	)
	if os.Getenv("SLK_BROWSER_HEADFUL") != "" {
		opts = append(opts, chromedp.VisibleWindow)
	}
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	defer cancelAlloc()
	ctx, cancelBrowser := chromedp.NewContext(allocCtx)
	defer cancelBrowser()
	defer func() { _ = chromedp.Cancel(ctx) }()
	if err := chromedp.Do(ctx, chromedp.Navigate("https://app.slack.com/")); err != nil {
		t.Fatalf("navigate: %v", err)
	}

	start := time.Now()
	var s Session
	for {
		s, err = sessionReader{ctx}.session()
		if err != nil {
			t.Logf("t+%s read error: %v", time.Since(start).Round(time.Second), err)
		}
		var urls []string
		if infos, gerr := chromedp.CallBrowser(ctx, target.GetTargets, target.GetTargetsParams{}); gerr == nil {
			for _, ti := range infos.TargetInfos {
				if ti != nil && ti.Type == "page" {
					urls = append(urls, ti.URL)
				}
			}
		}
		t.Logf("t+%s cookie=%v tokens=%d domains=%v tabs=%v",
			time.Since(start).Round(time.Second), s.Cookie != "", len(s.Tokens), s.Domains, urls)
		if s.Complete() || time.Since(start) > 40*time.Second {
			break
		}
		time.Sleep(3 * time.Second)
	}
	if !s.Complete() {
		t.Logf("no session detected after %s", time.Since(start).Round(time.Second))
	}

	// Does Slack accept the cookie the browser holds? The answer decides
	// between "session dead server-side" and "browser not sending it".
	res2, err := chromedp.CallBrowser(ctx, storage.GetCookies, storage.GetCookiesParams{})
	if err != nil {
		t.Fatalf("cookies: %v", err)
	}
	found := false
	for _, c := range res2.Cookies {
		if c == nil || c.Name != "d" {
			continue
		}
		found = true
		exp := "session"
		if !c.Session {
			exp = time.Unix(int64(c.Expires), 0).UTC().Format(time.RFC3339)
		}
		t.Logf("d cookie: domain=%s expires=%s len=%d prefix=%s...", c.Domain, exp, len(c.Value), c.Value[:10])
		client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		req, _ := http.NewRequest("GET", "https://app.slack.com/", nil)
		req.AddCookie(&http.Cookie{Name: "d", Value: c.Value})
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("app.slack.com with d: %v", err)
		}
		resp.Body.Close()
		t.Logf("app.slack.com with the d cookie: status=%d location=%s", resp.StatusCode, resp.Header.Get("Location"))

		// The redirect says nothing about liveness: slack.com 302s to its
		// locale page even when signed in, and that page then lists the
		// session's workspaces. Count them instead.
		req2, _ := http.NewRequest("GET", "https://slack.com/", nil)
		req2.AddCookie(&http.Cookie{Name: "d", Value: c.Value})
		req2.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0.0.0 Safari/537.36")
		live := &http.Client{Timeout: 15 * time.Second}
		resp2, err := live.Do(req2)
		if err != nil {
			t.Fatalf("slack.com with d: %v", err)
		}
		body, _ := io.ReadAll(io.LimitReader(resp2.Body, 5<<20))
		resp2.Body.Close()
		re := regexp.MustCompile(`https://([a-zA-Z0-9.-]+\.slack\.com)`)
		seen := map[string]bool{}
		for _, m := range re.FindAllStringSubmatch(string(body), -1) {
			seen[m[1]] = true
		}
		t.Logf("slack.com landing page with the d cookie: status=%d workspace-hosts=%v", resp2.StatusCode, keys(seen))
	}
	if !found {
		t.Log("no d cookie in the profile")
	}
}
