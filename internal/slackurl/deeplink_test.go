package slackurl

import "testing"

// Slack's mrkdwn escapes & as &amp; inside a link target, and Go's query
// parser drops a pair containing ';', so an undecoded target loses its id.
func TestParseDeepLink_DecodesWireEscapes(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want DeepLink
	}{
		{"slack://user?team=T1&amp;id=U1", DeepLink{Kind: "user", ID: "U1", TeamID: "T1"}},
		{"slack://user?team=T1&id=U1", DeepLink{Kind: "user", ID: "U1", TeamID: "T1"}},
		{"slack://channel?team=E1&amp;id=CFAKE0001", DeepLink{Kind: "channel", ID: "CFAKE0001", TeamID: "E1"}},
		{"SLACK://Channel?id=C1", DeepLink{Kind: "channel", ID: "C1"}},
		{"slack://app?id=A1&amp;team=T1", DeepLink{Kind: "app", ID: "A1", TeamID: "T1"}},
	} {
		got, ok := ParseDeepLink(tc.raw)
		if !ok || got != tc.want {
			t.Errorf("ParseDeepLink(%q) = %+v, %v; want %+v, true", tc.raw, got, ok, tc.want)
		}
	}
}

func TestParseDeepLink_Rejects(t *testing.T) {
	for _, raw := range []string{"https://example.com/?id=U1", "slack://app/%zz", "", "javascript:x"} {
		if dl, ok := ParseDeepLink(raw); ok {
			t.Errorf("ParseDeepLink(%q) = %+v, true; want false", raw, dl)
		}
	}
}

func TestDeepLinkTokenRe(t *testing.T) {
	text := "*<slack://user?team=T1&amp;id=U1|@Ada Lovelace> created* <slack://channel?id=C1> <https://x.example|y> <#C2|z>"
	got := DeepLinkTokenRe.FindAllStringSubmatch(text, -1)
	if len(got) != 2 {
		t.Fatalf("matches = %q, want the two slack:// tokens", got)
	}
	if got[0][1] != "slack://user?team=T1&amp;id=U1" || got[0][2] != "@Ada Lovelace" {
		t.Errorf("first = %q", got[0])
	}
	if got[1][1] != "slack://channel?id=C1" || got[1][2] != "" {
		t.Errorf("second = %q", got[1])
	}
}

func TestDeepLinkLabel(t *testing.T) {
	users := map[string]string{"U1": "ada"}
	chans := map[string]string{"C1": "general"}
	for _, tc := range []struct {
		raw, label, want string
	}{
		{"slack://user?id=U1", "@Ada Lovelace", "@Ada Lovelace"},
		{"slack://user?id=U1", "", "@ada"},
		{"slack://user?id=U9", "", "@U9"},
		{"slack://channel?id=C1", "", "#general"},
		{"slack://channel?id=C1", "#ops", "#ops"},
		{"slack://channel?id=C9", "", "#C9"},
		{"slack://app?id=A1", "", "slack://app?id=A1"},
		{"slack://app?id=A1", "Open app", "Open app"},
		{"slack://user?team=T1&amp;id=U1", "", "@ada"},
	} {
		if got := DeepLinkLabel(tc.raw, tc.label, MapLookup(users), MapLookup(chans)); got != tc.want {
			t.Errorf("DeepLinkLabel(%q, %q) = %q, want %q", tc.raw, tc.label, got, tc.want)
		}
	}
}

func TestDeepLinkLabelNilResolvers(t *testing.T) {
	if got := DeepLinkLabel("slack://user?id=U1", "", nil, MapLookup(nil)); got != "@U1" {
		t.Errorf("got %q, want @U1", got)
	}
}
