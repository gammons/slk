package emoji

import (
	"strings"
	"testing"
)

func TestUnicodeToShortcodes_KeepsJoinedEmoji(t *testing.T) {
	// Family ZWJ sequence should not be split into component shortcodes.
	in := "hi 👨\u200d👩\u200d👧 bye"
	got := UnicodeToShortcodes(in)
	// Accept either intact original or a single shortcode replacement for the whole sequence.
	if strings.Count(got, ":man:") > 0 || strings.Count(got, ":woman:") > 0 || strings.Count(got, ":girl:") > 0 {
		t.Fatalf("split joined emoji: %q", got)
	}
	if !strings.Contains(got, "👨\u200d👩\u200d👧") && strings.Count(got, ":") < 2 {
		t.Fatalf("unexpected result: %q", got)
	}
}

func TestUnicodeToShortcodes_Basic(t *testing.T) {
	got := UnicodeToShortcodes("hello 😀")
	if got != "hello :grinning:" {
		t.Fatalf("got %q", got)
	}
}
