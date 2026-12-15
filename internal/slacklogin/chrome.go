package slacklogin

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/chromedp/cdproto/domstorage"
	"github.com/chromedp/cdproto/storage"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"

	slackclient "github.com/gammons/slk/internal/slack"
	"github.com/gammons/slk/internal/slackdesktop"
)

var (
	// ErrTimeout means the user did not finish signing in in time.
	ErrTimeout = errors.New("timed out waiting for Slack sign-in")
	// ErrWindowClosed means the sign-in window went away first.
	ErrWindowClosed = errors.New("the browser window closed before sign-in finished")
	// ErrNotSignedIn means the profile holds no Slack session.
	ErrNotSignedIn = errors.New("slk's browser profile is not signed in to Slack")
)

const (
	defaultStartURL     = "https://app.slack.com/"
	defaultLoginTimeout = 5 * time.Minute
	defaultHarvestWait  = 75 * time.Second
	pollInterval        = time.Second
	// The origin that keeps the web client's localConfig_v2. Both the
	// tab filter in sessionReader and localConfigJS test it.
	appSlackOrigin = "https://app.slack.com"
	// How often a failed initial page load is retried. Headful stops
	// after a few (the window stays open; the address bar is the
	// user's), headless a little longer since nobody is there to drive
	// it.
	navRetries         = 3
	navRetryBackoff    = 2 * time.Second
	navHeadlessRetries = 5
	navRetryPeriod     = 5 * time.Second
	// Checking a cookie against slack.com's launcher page: retried with
	// this pause, and given up on after this many failures (the network
	// is down; the caller sees what we have).
	scrapeBackoff  = 3 * time.Second
	maxScrapeFails = 5
	// Booting one workspace's client so it writes its tokens: how long
	// it may take, and when the hand-off link is followed instead.
	bootPerDomainWait = 25 * time.Second
	bootRescueAfter   = 8 * time.Second
)

// Options says which browser and profile to drive.
type Options struct {
	// Browser is the executable (see FindBrowser).
	Browser string
	// ProfileDir is slk's own browser profile; created 0700 if missing.
	ProfileDir string
	// StartURL is where the window opens; app.slack.com by default. A
	// workspace URL (https://acme.slack.com) goes straight to its sign-in.
	StartURL string
	// Domains hints at the workspace subdomains to boot for their tokens,
	// when one is known ahead of time (a renewal knows the workspace it
	// serves). The launcher page answers for the rest.
	Domains []string
	// Timeout bounds the wait for a session: five minutes for Login,
	// seventy-five seconds for Harvest, when zero.
	Timeout time.Duration
	// Log, when set, receives progress notes; the browser window itself
	// is the primary signal.
	Log func(format string, args ...any)
}

// Login opens a visible browser window on the profile and returns the
// session: the d cookie, plus the xoxc tokens the web client wrote while
// slk walked it through each workspace. The user only signs in (SSO, 2FA);
// with a profile that already holds a live session, no sign-in is needed.
func Login(ctx context.Context, o Options) (Session, error) {
	if o.Timeout == 0 {
		o.Timeout = defaultLoginTimeout
	}
	return drive(ctx, o, false)
}

// Harvest reads the session from the profile with no visible window, driving
// the client headless through the workspaces so it produces its tokens.
// ErrNotSignedIn when the profile holds no live session (a stale cookie
// whose launcher page answers nothing); the network failing is an error.
func Harvest(ctx context.Context, o Options) (Session, error) {
	if o.Timeout == 0 {
		o.Timeout = defaultHarvestWait
	}
	s, err := drive(ctx, o, true)
	if errors.Is(err, ErrTimeout) && s.Cookie == "" {
		return s, ErrNotSignedIn
	}
	return s, err
}

func drive(ctx context.Context, o Options, headless bool) (Session, error) {
	if o.Browser == "" || o.ProfileDir == "" {
		return Session{}, errors.New("slacklogin: Browser and ProfileDir are required")
	}
	if o.StartURL == "" {
		o.StartURL = defaultStartURL
	}
	if err := os.MkdirAll(o.ProfileDir, 0o700); err != nil {
		return Session{}, fmt.Errorf("creating browser profile: %w", err)
	}

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(o.Browser),
		chromedp.UserDataDir(o.ProfileDir),
		// Identity providers (Google, Okta, ...) refuse to sign in a
		// browser that announces automation. The user types into this
		// window themselves; slk only reads cookies and localStorage.
		chromedp.Flag("enable-automation", false),
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
	)
	if !headless {
		opts = append(opts, chromedp.VisibleWindow)
	}
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(ctx, opts...)
	defer cancelAlloc()
	bctx, cancelBrowser := chromedp.NewContext(allocCtx)
	defer cancelBrowser()
	// Close the browser gracefully, so it writes its cookies to the
	// profile: a killed browser can lose the session it just made.
	defer func() { _ = chromedp.Cancel(bctx) }()

	logf := o.Log
	if logf == nil {
		logf = func(string, ...any) {}
	}
	loaded, err := navigateStart(bctx, o.StartURL, headless, logf)
	if err != nil {
		return Session{}, fmt.Errorf("starting %s: %w", o.Browser, err)
	}
	if !loaded {
		logf("Slack's page did not load; the browser stays open — you can type %s in its address bar yourself.", o.StartURL)
	}

	tabs := sessionReader{ctx: bctx}
	deadline := time.NewTimer(o.Timeout)
	defer deadline.Stop()
	tick := time.NewTicker(pollInterval)
	defer tick.Stop()

	// Tokens are collected across polls: the browser exposes an origin's
	// localStorage only while a page of that origin is open, so a token
	// seen earlier can vanish from the read when the client navigates
	// away. What was seen once is kept here.
	collected := map[string]string{}
	withCollected := func(s Session) Session {
		for k, v := range collected {
			if s.Tokens == nil {
				s.Tokens = map[string]string{}
			}
			s.Tokens[k] = v
		}
		return s
	}

	// A pre-existing cookie is checked against slack.com's launcher page
	// (which lists the workspaces of a live session): a live one goes
	// straight to booting the client, no sign-in needed. A dead one must
	// be replaced — Slack issues a new d value at sign-in — so a stale
	// cookie never reads as done.
	var baseline string
	boot := bootPhase{hint: o.Domains, done: map[string]bool{}}
	var lastScrape time.Time
	var scrapeFails int
	var last Session
	first := true
	for {
		if !first {
			select {
			case <-ctx.Done():
				return withCollected(last), ctx.Err()
			case <-bctx.Done():
				if headless {
					return withCollected(last), bctx.Err()
				}
				return withCollected(last), finished(last, ErrWindowClosed)
			case <-deadline.C:
				return withCollected(last), ErrTimeout
			case <-tick.C:
			}
		}
		first = false

		s, err := tabs.session()
		if err != nil {
			if ctx.Err() != nil {
				return withCollected(last), ctx.Err()
			}
			if !headless {
				return withCollected(last), finished(last, ErrWindowClosed)
			}
			return withCollected(last), err
		}
		last = s
		for k, v := range s.Tokens {
			collected[k] = v
		}

		// Tokens the client wrote before slk started booting anything
		// (a profile that was used with the client before) are the
		// fastest way out. Once booting has begun, bootPhase decides
		// when there are enough.
		if !boot.validated && s.Cookie != "" && s.Cookie != baseline && len(collected) > 0 {
			return withCollected(s), nil
		}

		// Which workspaces does the cookie serve? The launcher page
		// answers for a live cookie; an empty answer means Slack ended
		// the session.
		if s.Cookie != "" && s.Cookie != baseline && !boot.validated {
			if time.Since(lastScrape) < scrapeBackoff {
				continue
			}
			lastScrape = time.Now()
			ds, err := slackclient.WorkspaceDomains(ctx, slackclient.EncodeDCookie(s.Cookie))
			switch {
			case err == nil && len(ds) > 0:
				boot.validated = true
				boot.domains = unionDomains(o.Domains, ds)
				logf("Session is live for %s.", strings.Join(boot.domains, ", "))
			case err == nil:
				// Dead cookie. Headless has nobody to re-sign in: report
				// it; headful waits for the sign-in to replace it.
				baseline = s.Cookie
				if headless {
					return withCollected(s), ErrNotSignedIn
				}
				logf("The stored session is no longer valid; please sign in in the window.")
			default:
				scrapeFails++
				if scrapeFails >= maxScrapeFails {
					// The network is not usable anyway; hand what we
					// have to the caller.
					return withCollected(s), nil
				}
				logf("Could not check the session (%v); retrying.", err)
			}
			continue
		}

		// Boot: with a live cookie, make the web client write its token
		// store, one workspace per tab so the earlier ones keep their
		// storage area alive for the reads.
		if boot.validated && s.Cookie != "" {
			if boot.step(bctx, s, collected, logf) {
				s.Domains = unionDomains(s.Domains, boot.domains)
				return withCollected(s), nil
			}
		}
	}
}

// unionDomains merges two domain lists, keeping order and uniqueness.
func unionDomains(a, b []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(a)+len(b))
	for _, d := range append(append([]string{}, a...), b...) {
		if d == "" || seen[d] {
			continue
		}
		seen[d] = true
		out = append(out, d)
	}
	return out
}

// bootPhase drives the browser through each workspace's client so it writes
// its xoxc tokens into localConfig_v2. The workspaces boot one after another
// in the same tab: a token, once seen, is kept by the caller's collected map,
// because the browser only exposes an origin's localStorage while one of its
// pages is open, and booting the next workspace navigates away from it.
type bootPhase struct {
	hint      []string // domains known ahead of time (a renewal's workspace)
	validated bool
	domains   []string
	done      map[string]bool
	current   string
	startedAt time.Time
	hadTokens int
	rescued   bool
}

// step runs one boot step. It reports whether the phase is over.
func (b *bootPhase) step(ctx context.Context, s Session, collected map[string]string, logf func(string, ...any)) bool {
	missing := 0
	for _, d := range b.domains {
		if !b.done[d] {
			missing++
		}
	}
	if missing == 0 || len(collected) >= len(b.domains) {
		return true
	}
	if b.current == "" {
		for _, d := range b.domains {
			if !b.done[d] {
				b.current = d
				break
			}
		}
		b.startedAt = time.Now()
		b.hadTokens = len(collected)
		b.rescued = false
		url := fmt.Sprintf("https://%s.slack.com/messages", b.current)
		logf("Loading the %s workspace to pick up its token...", b.current)
		if err := chromedp.Do(ctx, chromedp.Navigate(url)); err != nil {
			var le *chromedp.LoadError
			if !errors.As(err, &le) {
				// The browser itself is gone; the caller's error paths
				// handle that on the next read.
				return true
			}
			logf("could not load %s (%v)", url, err)
		}
		return false
	}
	// A token appearing means this workspace's client booted.
	if len(collected) > b.hadTokens {
		b.done[b.current] = true
		b.current = ""
		return false
	}
	// The workspace handoff page sometimes stops and waits for a click:
	// its "use Slack in your browser" link names the client URL to load.
	if time.Since(b.startedAt) > bootRescueAfter && !b.rescued {
		b.rescued = true
		href, err := chromedp.Run(ctx, chromedp.Evaluate[string](clientLinkJS))
		if err == nil && href != "" {
			logf("Following the hand-off link to the client...")
			_ = chromedp.Do(ctx, chromedp.Navigate(href))
		}
	}
	if time.Since(b.startedAt) > bootPerDomainWait {
		logf("%s did not produce a token in time; moving on.", b.current)
		b.done[b.current] = true
		b.current = ""
	}
	return false
}

// clientLinkJS reads the href of the client link on a hand-off page, "" when
// there is none.
const clientLinkJS = `((document.querySelector("a[href*='app.slack.com/client/'],a[href*='/client/']") || {}).href) || ""`

// finished reports err, unless the session the last read saw is already
// complete: the user signing in and then closing the window before the next
// poll is a success, not an error.
func finished(s Session, err error) error {
	if s.Complete() {
		return nil
	}
	return err
}

// sessionReader reads the session out of the browser: cookies browser-wide,
// the web client's tokens through the DOMStorage domain (no per-tab attach —
// the user can end up in a tab other than the one slk opened), and workspace
// domains from the open tabs' URLs.
type sessionReader struct {
	ctx context.Context
}

// session reads one snapshot. A cookie read error means the browser is gone.
func (r sessionReader) session() (Session, error) {
	res, err := chromedp.CallBrowser(r.ctx, storage.GetCookies, storage.GetCookiesParams{})
	if err != nil {
		return Session{}, err
	}
	cs := make([]cookie, 0, len(res.Cookies))
	for _, c := range res.Cookies {
		if c != nil {
			cs = append(cs, cookie{Name: c.Name, Value: c.Value, Domain: c.Domain})
		}
	}
	s := Session{Cookie: dCookie(cs)}
	s.Tokens = r.tokens()
	s.Domains = r.domains()
	return s, nil
}

// tokens reads localConfig_v2. Primary: DOMStorage.getDOMStorageItems for the
// app.slack.com origin, which works whatever tab the web client lives in.
// Fallback: evaluate on slk's own tab. Both may come up empty while the page
// is mid-navigation; that is not an error.
func (r sessionReader) tokens() map[string]string {
	res, err := chromedp.Call(r.ctx, domstorage.GetDOMStorageItems, domstorage.GetDOMStorageItemsParams{
		StorageID: &domstorage.StorageID{SecurityOrigin: appSlackOrigin, IsLocalStorage: true},
	})
	if err == nil {
		for _, item := range res.Entries {
			if len(item) == 2 && item[0] == "localConfig_v2" {
				if toks, err := slackdesktop.TeamTokens(item[1]); err == nil && len(toks) > 0 {
					return toks
				}
			}
		}
	}
	raw, err := chromedp.Run(r.ctx, chromedp.Evaluate[string](localConfigJS))
	if err != nil || raw == "" {
		return nil
	}
	toks, err := slackdesktop.TeamTokens(raw)
	if err != nil {
		return nil
	}
	return toks
}

// domains lists the workspace subdomains of the *.slack.com pages currently
// open, app.slack.com and the bare slack.com excluded: the client sometimes
// stops at its "Launching <workspace>" interstitial, and that page's host
// names the workspace to mint a token for.
func (r sessionReader) domains() []string {
	infos, err := chromedp.CallBrowser(r.ctx, target.GetTargets, target.GetTargetsParams{})
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, ti := range infos.TargetInfos {
		if ti == nil || ti.Type != "page" {
			continue
		}
		d, ok := workspaceDomain(ti.URL)
		if !ok || seen[d] {
			continue
		}
		seen[d] = true
		out = append(out, d)
	}
	sort.Strings(out)
	return out
}

// workspaceDomain reads a workspace subdomain from a page URL: the host
// without ".slack.com". app.slack.com (the client shell) and slack.com (the
// marketing site, which would mint against slack.slack.com) give nothing.
func workspaceDomain(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", false
	}
	d, ok := strings.CutSuffix(u.Hostname(), ".slack.com")
	if !ok || d == "" || d == "app" {
		return "", false
	}
	return d, true
}

// navigateStart loads startURL. A page-load error (Slack's edge hiccuped, a
// captive portal) does not end the run: the load is retried a bounded number
// of times, headless a little longer since nobody is there to drive the
// browser. True when the page loaded; false means keep polling anyway (the
// user can use the address bar). An error means the browser is unusable.
func navigateStart(ctx context.Context, url string, headless bool, logf func(string, ...any)) (bool, error) {
	attempts, wait := navRetries, navRetryBackoff
	if headless {
		attempts, wait = navHeadlessRetries, navRetryPeriod
	}
	for i := 0; i < attempts; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return false, ctx.Err()
			case <-time.After(wait):
			}
		}
		err := chromedp.Do(ctx, chromedp.Navigate(url))
		if err == nil {
			return true, nil
		}
		var le *chromedp.LoadError
		if !errors.As(err, &le) {
			return false, err
		}
		logf("could not load %s (%v)", url, err)
	}
	return false, nil
}

// localConfigJS reads the web client's localConfig_v2, only on appSlackOrigin;
// "" elsewhere (a workspace or identity-provider page during sign-in).
const localConfigJS = `(location.origin === "https://app.slack.com" && localStorage.getItem("localConfig_v2")) || ""`
