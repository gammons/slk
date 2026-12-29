package words

import (
	"strings"
	"testing"
)

func TestSplit(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"plain", "helo there, wrold!", "helo there wrold"},
		{"apostrophes", "don't don’t 'quoted'", "don't don’t quoted"},
		{"hyphen stays whole", "a well-known - thing", "well-known thing"},
		{"accents", "café naïve", "café naïve"},
		{"mention and channel", "hi @grnt.a see #generl ok", "hi see ok"},
		{"emoji code", "nice :thumbsup_all: work", "nice work"},
		{"links", "see https://exmple.com/a?b=c and www.exmple.com or exmple.com now", "see and or now"},
		{"markdown link keeps label", "[my labl](https://x.io/abc) end", "my labl end"},
		{"email", "mail bob@exmple.com today", "mail today"},
		{"paths", "edit ~/confg/slk and /usr/lcal/bin or a/b/cc now", "edit and or now"},
		{"one slash is prose", "and/or", "and or"},
		{"inline code", "run `go tst` now", "run now"},
		{"fence", "before\n```\nfunc mian()\n```\nafter", "before after"},
		{"open fence", "before\n```\nfunc mian()", "before"},
		{"slash command", "/remnd me later", "me later"},
		{"digits and underscores", "v2beta foo_bar abc123 fine", "fine"},
		{"inner capitals", "API fooBar GitHub Monday", "Monday"},
		{"single letters", "I a x go", "go"},
		{"scripts without spaces", "hello 日本語 ไทย カナ", "hello"},
		{"cyrillic", "привет мир", "привет мир"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, w := range Split(tc.in) {
				if tc.in[w.Start:w.End] != w.Text {
					t.Errorf("offsets %d:%d are not %q", w.Start, w.End, w.Text)
				}
				got = append(got, w.Text)
			}
			if s := strings.Join(got, " "); s != tc.want {
				t.Errorf("got %q, want %q", s, tc.want)
			}
		})
	}
}

// Times, ratios and quoted or bracketed links are ordinary chat; the
// text around what is skipped must still be checked.
func TestSplitKeepsTheTextAround(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"time is not an emoji code", "at 12:30:45 helo", "at helo"},
		{"link in parentheses", "(see https://exmple.com) helo", "see helo"},
		{"sentence without a space", "done.Next helo", "helo"},
		{"ellipsis", "wait...what", "wait what"},
		{"capital after a hyphen", "Jean-Luc E-Mail", "Jean-Luc E-Mail"},
		{"emphasis", "*helo* _wrold_ ~~gone~~", "helo wrold gone"},
		{"inline code does not cross lines", "a ` stray\nhelo ` there", "stray helo there"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, w := range Split(tc.in) {
				got = append(got, w.Text)
			}
			if s := strings.Join(got, " "); s != tc.want {
				t.Errorf("got %q, want %q", s, tc.want)
			}
		})
	}
}
