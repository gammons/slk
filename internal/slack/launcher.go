package slackclient

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

// EncodeDCookie returns the d cookie in its URL-encoded form, the one Slack
// sends and the desktop flow stores. DevTools' Application tab can show it
// decoded (xoxd-AbC/def+Ghi==); an encoded value has none of /+= and is kept
// as is.
func EncodeDCookie(cookie string) string {
	if !strings.ContainsAny(cookie, "/+=") {
		return cookie
	}
	return url.QueryEscape(cookie)
}

// WorkspaceDomains lists the Slack workspaces a session belongs to, by
// loading slack.com with the session's d cookie and reading the workspace
// links from the page it serves (for a signed-in session that page is the
// launcher, which lists every workspace of the account). This is how the
// login flow learns which workspaces to mint tokens for when the web client
// never loaded its token store: the cookie alone is enough.
//
// Only workspace hosts come back: slack.com itself and the shell
// subdomains (app, api, files, ...) are left out.
func WorkspaceDomains(ctx context.Context, dCookie string) ([]string, error) {
	client := newCookieHTTPClient(dCookie, nil)
	client.Timeout = 15 * time.Second
	return workspaceDomainsAt(ctx, client, "https://slack.com/", dCookie)
}

var workspaceHostRE = regexp.MustCompile(`https://([A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*)\.slack\.com`)

// launcherSkip are the slack.com subdomains that are not workspaces.
var launcherSkip = map[string]bool{
	"a8i": true, "admin": true, "api": true, "app": true, "downloads": true,
	"edge": true, "files": true, "join": true, "status": true,
}

func workspaceDomainsAt(ctx context.Context, client *http.Client, url, dCookie string) ([]string, error) {
	const maxAttempts = 3
	for attempt := 1; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		req.AddCookie(&http.Cookie{Name: "d", Value: dCookie})

		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			wait := parseRetryAfter(resp.Header.Get("Retry-After"), 2*time.Second)
			resp.Body.Close()
			if attempt >= maxAttempts {
				return nil, fmt.Errorf("slack rate-limited the request (HTTP 429); wait a minute and try again")
			}
			timer := time.NewTimer(wait)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			}
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, fmt.Errorf("status %d", resp.StatusCode)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 5<<20))
		resp.Body.Close()
		if err != nil {
			return nil, err
		}

		seen := map[string]bool{}
		var out []string
		for _, m := range workspaceHostRE.FindAllStringSubmatch(string(body), -1) {
			d := m[1]
			if launcherSkip[strings.SplitN(d, ".", 2)[0]] || seen[d] {
				continue
			}
			seen[d] = true
			out = append(out, d)
		}
		sort.Strings(out)
		return out, nil
	}
}
