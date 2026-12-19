package slacklogin

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// TestBootDiagnostic watches one workspace's boot: where the navigation
// lands, whether the client writes its tokens, and what links a stuck
// hand-off page offers. Opt-in: SLK_BROWSER_TEST=1, SLK_BROWSER_PROFILE set,
// SLK_BOOT_DOMAIN naming the workspace.
func TestBootDiagnostic(t *testing.T) {
	if os.Getenv("SLK_BROWSER_TEST") == "" {
		t.Skip("set SLK_BROWSER_TEST=1 to drive a real browser")
	}
	domain := os.Getenv("SLK_BOOT_DOMAIN")
	if domain == "" {
		t.Skip("set SLK_BOOT_DOMAIN=<workspace subdomain>")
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

	if err := chromedp.Do(ctx, chromedp.Navigate("https://"+domain+".slack.com/messages")); err != nil {
		t.Fatalf("navigate: %v", err)
	}
	start := time.Now()
	for time.Since(start) < 40*time.Second {
		r := sessionReader{ctx}
		s, err := r.session()
		if err != nil {
			t.Logf("t+%s read error: %v", time.Since(start).Round(time.Second), err)
			continue
		}
		loc, _ := chromedp.Run(ctx, chromedp.Evaluate[string](`location.href`))
		links, _ := chromedp.Run(ctx, chromedp.Evaluate[string](
			`Array.from(document.querySelectorAll("a")).map(a=>a.href).filter(h=>h&&h.indexOf("slack.com/client")>=0).slice(0,3).join(" | ")`))
		t.Logf("t+%s url=%s tokens=%d domains=%v clientlinks=[%s]",
			time.Since(start).Round(time.Second), loc, len(s.Tokens), s.Domains, links)
		if s.Complete() && len(s.Tokens) > 0 {
			break
		}
		time.Sleep(2 * time.Second)
	}
}
