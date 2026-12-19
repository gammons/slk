package slacklogin

import "strings"

// Session is what a signed-in Slack browser profile holds.
type Session struct {
	// Cookie is the `d` session cookie value as the browser stores it.
	Cookie string
	// Tokens maps team ID to that team's xoxc token, from the web
	// client's localConfig_v2, when a workspace client actually booted in
	// the browser. Optional: with the cookie alone the caller can learn
	// the workspaces from slack.com's launcher page and mint tokens.
	Tokens map[string]string
	// Domains holds the workspace subdomains seen in open tabs (host
	// without ".slack.com", e.g. "acme" or "acme.enterprise"), when any
	// *.slack.com page is open. Optional, like Tokens.
	Domains []string
}

// Complete reports whether the browser part is done: the session cookie
// exists. Tokens and domains are bonuses read opportunistically along the
// way; everything else (which workspaces, which tokens) the caller resolves
// over HTTP with the cookie.
func (s Session) Complete() bool {
	return s.Cookie != ""
}

// cookie is the part of a browser cookie dCookie looks at.
type cookie struct {
	Name, Value, Domain string
}

// dCookie returns the Slack session cookie among cs: named d, scoped to
// slack.com, holding an xoxd- value. "" when there is none (signed out).
func dCookie(cs []cookie) string {
	for _, c := range cs {
		if c.Name != "d" || !strings.HasPrefix(c.Value, "xoxd-") {
			continue
		}
		if strings.TrimPrefix(c.Domain, ".") == "slack.com" {
			return c.Value
		}
	}
	return ""
}
