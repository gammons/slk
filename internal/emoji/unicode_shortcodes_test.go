package emoji

import "testing"

func TestUnicodeToShortcodes_KeepsJoinedEmoji(t *testing.T) {
	// Family ZWJ sequence should normalize as one shortcode, not split components.
	got := UnicodeToShortcodes("hi 👨\u200d👩\u200d👧 bye")
	want := "hi :man-woman-girl: bye"
	if got != want {
		t.Fatalf("UnicodeToShortcodes = %q, want %q", got, want)
	}
}

func TestUnicodeToShortcodes_KeepsSkinTone(t *testing.T) {
	got := UnicodeToShortcodes("hi 👍🏽 bye")
	want := "hi 👍🏽 bye"
	if got != want {
		t.Fatalf("UnicodeToShortcodes = %q, want %q", got, want)
	}
}

func TestUnicodeToShortcodes_Basic(t *testing.T) {
	got := UnicodeToShortcodes("hello 😀")
	if got != "hello :grinning:" {
		t.Fatalf("got %q", got)
	}
}
