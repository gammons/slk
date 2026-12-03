package messages

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestWrapQuoted_ShortTextStaysOneLine(t *testing.T) {
	got := WrapQuoted("hello world", 40, QuotedPreviewLines)
	if len(got) != 1 || got[0] != PreviewPad+"hello world" {
		t.Fatalf("WrapQuoted = %#v, want one unwrapped %q line", got, PreviewPad+"hello world")
	}
	if strings.Contains(got[0], ">") {
		t.Fatalf("preview kept a quote marker: %q", got[0])
	}
}

func TestWrapQuoted_BreaksOnWordsAndAlignsContinuations(t *testing.T) {
	// PreviewPad is 2 columns. text width at 10 is 8, so "alpha beta"
	// (10) wraps, and the continuation uses the same pad as the first line.
	got := WrapQuoted("alpha beta", 10, QuotedPreviewLines)
	want := []string{PreviewPad + "alpha", PreviewPad + "beta"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("WrapQuoted = %#v, want %#v", got, want)
	}
}

func TestWrapQuoted_FoldsNewlines(t *testing.T) {
	got := WrapQuoted("hello\nworld", 40, QuotedPreviewLines)
	if len(got) != 1 || !strings.Contains(got[0], "hello world") {
		t.Fatalf("newline should fold into one line, got %#v", got)
	}
}

func TestWrapQuoted_CapsAndEllipsizes(t *testing.T) {
	// Pad is 2, so text width at 7 is 5: each of "one".."five" is its own line.
	got := WrapQuoted("one two three four five", 7, 3)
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
	if strings.Contains(plain, ">") {
		t.Fatalf("capped preview has a quote marker:\n%s", plain)
	}
}

func TestWrapQuoted_WideCharactersStayWithinWidth(t *testing.T) {
	const width = 10
	for _, text := range []string{
		strings.Repeat("你", 20),
		strings.Repeat("👍", 20),
		"alpha " + strings.Repeat("你", 20) + " omega",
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
	// Pad is 2, so the text width is 6. The word cannot sit on one line.
	if len(got) < 2 {
		t.Fatalf("long word stayed on one line: %#v", got)
	}
	for _, line := range got {
		if lipgloss.Width(line) > 8 {
			t.Fatalf("line width %d: %q", lipgloss.Width(line), line)
		}
	}
}

func TestWrapQuoted_CarriesStyleOntoEachLine(t *testing.T) {
	// A bold run that covers several words. WordWrap leaves the opener
	// on the first word and the closer on the last; each continuation
	// has to repeat the opener because the line is drawn on its own.
	in := "\x1b[1malpha beta gamma delta\x1b[m"
	got := WrapQuoted(in, 12, 4)
	if len(got) < 2 {
		t.Fatalf("expected a wrap, got %#v", got)
	}
	for i, line := range got {
		if !strings.Contains(line, "\x1b[1m") {
			t.Fatalf("line %d lost bold: %q\nall: %#v", i, line, got)
		}
		plain := ansi.Strip(line)
		if strings.HasPrefix(strings.TrimPrefix(plain, PreviewPad), " ") {
			t.Fatalf("line %d indents past the shared pad: %q", i, plain)
		}
	}
}
