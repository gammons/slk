package slackurl

import (
	"net/url"
	"regexp"
	"strings"
)

// DeepLinkTokenRe matches a slack:// deep link in mrkdwn wire text,
// <slack://HOST?QUERY> or <slack://HOST?QUERY|label>, as apps such as
// Jira (slack://user?team=T…&id=U…) and incident bots
// (slack://channel?team=T…&id=C…) send them. Group 1 is the target as
// sent (still entity-escaped: & arrives as &amp;), group 2 the optional
// label.
//
// Read side only. slack:// is deliberately not in linkscheme.Prefixes:
// that list also decides what a typed URL becomes on send.
var DeepLinkTokenRe = regexp.MustCompile(`<(slack://[^|>\s]+)(?:\|([^>]+))?>`)

// DeepLink is a parsed slack:// address.
type DeepLink struct {
	Kind   string // the host, lowercased: "user", "channel", "app", …
	ID     string // the id query parameter
	TeamID string // the team query parameter, when present
}

// ParseDeepLink reads a slack:// address. It accepts the target as it
// appears in mrkdwn (with & escaped as &amp;). ok is false for any other
// scheme or an unparseable string.
func ParseDeepLink(raw string) (DeepLink, bool) {
	u, err := url.Parse(DecodeDeepLink(raw))
	if err != nil || !strings.EqualFold(u.Scheme, "slack") || u.Host == "" {
		return DeepLink{}, false
	}
	q := u.Query()
	return DeepLink{Kind: strings.ToLower(u.Host), ID: q.Get("id"), TeamID: q.Get("team")}, true
}

// DecodeDeepLink undoes the &amp; escape Slack applies to a link target
// in mrkdwn, so the address can be parsed (Go's query parser drops a
// pair containing ';') and handed on as a URL.
func DecodeDeepLink(raw string) string {
	return strings.ReplaceAll(strings.TrimSpace(raw), "&amp;", "&")
}

// DeepLinkLabel is the plain text a slack:// token reads as: its label
// when it has one, else "@name" for a user link and "#name" for a
// channel link (through the resolvers, else the raw id), else the
// decoded target. Either resolver may be nil; MapLookup adapts a map.
func DeepLinkLabel(raw, label string, userName, channelName func(id string) (string, bool)) string {
	if label != "" {
		return label
	}
	dl, ok := ParseDeepLink(raw)
	if !ok || dl.ID == "" || (dl.Kind != "user" && dl.Kind != "channel") {
		return DecodeDeepLink(raw)
	}
	resolve, prefix := userName, "@"
	if dl.Kind == "channel" {
		resolve, prefix = channelName, "#"
	}
	if resolve != nil {
		if name, ok := resolve(dl.ID); ok && name != "" {
			return prefix + name
		}
	}
	return prefix + dl.ID
}

// MapLookup adapts an id -> name map to DeepLinkLabel's resolver form.
// A nil map gives a nil resolver.
func MapLookup(m map[string]string) func(id string) (string, bool) {
	if m == nil {
		return nil
	}
	return func(id string) (string, bool) {
		name, ok := m[id]
		return name, ok
	}
}
