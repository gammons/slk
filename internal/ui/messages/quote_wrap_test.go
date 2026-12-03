package messages

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestWrapQuoted_ShortTextStaysOneLine(t *testing.T) {
	got := WrapQuoted("hello world", 40, QuotedPreviewLines)
	if len(got) != 1 || got[0] != QuotePrefix+"hello world" {
		t.Fatalf("WrapQuoted = %#v, want one unwrapped %q line", got, QuotePrefix+"hello world")
	}
}

func TestWrapQuoted_BreaksOnWordsAndIndentsContinuations(t *testing.T) {
	// "  > " is 4 columns. text width at 12 is 8, so "alpha beta" (10)
	// does not fit beside the marker and "beta" moves to the next line.
	got := WrapQuoted("alpha beta", 12, QuotedPreviewLines)
	want := []string{QuotePrefix + "alpha", QuoteIndent + "beta"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("WrapQuoted = %#v, want %#v", got, want)
	}
	if lipgloss.Width(QuotePrefix) != lipgloss.Width(QuoteIndent) {
		t.Fatalf("prefix width %d, indent width %d", lipgloss.Width(QuotePrefix), lipgloss.Width(QuoteIndent))
	}
}

func TestWrapQuoted_FoldsNewlines(t *testing.T) {
	got := WrapQuoted("hello\nworld", 40, QuotedPreviewLines)
	if len(got) != 1 || !strings.Contains(got[0], "hello world") {
		t.Fatalf("newline should fold into one line, got %#v", got)
	}
}

func TestWrapQuoted_CapsAndEllipsizes(t *testing.T) {
	// text width 5: each of "one".."five" is its own line.
	got := WrapQuoted("one two three four five", 9, 3)
	if len(got) != 3 {
		t.Fatalf("len = %d, want 3: %#v", len(got), got)
	}
	plain := ansi.Strip(strings.Join(got, "\n"))
	if strings.Contains(plain, "four") || strings.Contains(plain, "five") {
		t.Fatalf("cap leaked later words:\n%s", plain)
	}
	if !strings.Contains(got[2], "…") {
		t.Fatalf("last line %q, want an ellipsis", got[2])
	}
	if !strings.Contains(got[0], "one") || !strings.Contains(got[1], "two") {
		t.Fatalf("dropped the head of the message: %#v", got)
	}
}

func TestWrapQuoted_WideCharactersStayWithinWidth(t *testing.T) {
	const width = 10
	for _, text := range []string{
		strings.Repeat("你", 20),
		strings.Repeat("👍", 20),
		"alpha " + strings.Repeat("你", 8) + " omega",
	} {
		got := WrapQuoted(text, width, QuotedPreviewLines)
		if len(got) == 0 || len(got) > QuotedPreviewLines {
			t.Fatalf("len = %d for %q", len(got), text)
		}
		for _, line := range got {
			if w := lipgloss.Width(line); w > width {
				t.Fatalf("line width %d > %d: %q", w, width, line)
			}
		}
		joined := ansi.Strip(strings.Join(got, ""))
		// The cap cut this string; the last line has to say so.
		if !strings.Contains(got[len(got)-1], "…") {
			t.Fatalf("capped %q did not ellipsize: %#v", text, got)
		}
		if strings.Contains(joined, "omega") {
			t.Fatalf("capped wrap kept the tail of %q: %#v", text, got)
		}
	}
}

func TestWrapQuoted_HardBreaksALongWord(t *testing.T) {
	got := WrapQuoted("abcdefghij", 8, QuotedPreviewLines)
	// text width is 4. The word cannot sit on one line unbroken.
	if len(got) < 2 {
		t.Fatalf("long word stayed on one line: %#v", got)
	}
	for _, line := range got {
		if lipgloss.Width(line) > 8 {
			t.Fatalf("line width %d: %q", lipgloss.Width(line), line)
		}
	}
}
