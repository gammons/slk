package draftsview

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/gammons/slk/internal/ui/draftlist"
	"github.com/gammons/slk/internal/ui/messages"
)

func longPreview(n int) string {
	words := make([]string, n)
	for i := range words {
		words[i] = "w" + strings.Repeat("x", 3) + string(rune('a'+(i%26)))
	}
	return strings.Join(words, " ")
}

func plainLines(view string) []string {
	return strings.Split(ansi.Strip(view), "\n")
}

func TestView_ShortPreviewIsACardLikeThreads(t *testing.T) {
	m := New()
	m.SetFocused(true)
	m.SetRows([]draftlist.Row{
		{Destination: "#general", Age: "5m ago", Preview: "hello there"},
		{Destination: "#random", Age: "2h ago", Marker: "saved", Preview: "later"},
	})
	lines := plainLines(m.View(8, 60))
	if !strings.Contains(lines[0], "#general") || !strings.Contains(lines[0], "5m ago") {
		t.Fatalf("header = %q, want the recipient and relative time", lines[0])
	}
	if strings.Contains(lines[0], "hello there") || strings.Contains(lines[0], ">") {
		t.Fatalf("header swallowed the preview or kept a quote marker: %q", lines[0])
	}
	if !strings.Contains(lines[1], "hello there") || strings.Contains(lines[1], ">") {
		t.Fatalf("body = %q, want the draft text with no > prefix", lines[1])
	}
	if strings.TrimSpace(strings.TrimPrefix(lines[2], "▌")) != "" {
		t.Fatalf("line between cards = %q, want a blank separator", lines[2])
	}
	if !strings.Contains(lines[3], "#random") || !strings.Contains(lines[3], "[saved]") {
		t.Fatalf("next card = %q, want #random after the blank line", lines[3])
	}
}

func TestView_LongPreviewWrapsUnderTheHeader(t *testing.T) {
	m := New()
	m.SetFocused(true)
	preview := longPreview(30) + " tailtoken"
	m.SetRows([]draftlist.Row{{Destination: "#general", Age: "5m", Preview: preview}})
	lines := plainLines(m.View(12, 28))
	if strings.Contains(lines[0], "wxxxa") || strings.Contains(lines[0], ">") {
		t.Fatalf("header swallowed the preview: %q", lines[0])
	}
	if !strings.Contains(lines[0], "#general") || !strings.Contains(lines[0], "5m") {
		t.Fatalf("header = %q, want the destination and age", lines[0])
	}
	if strings.Contains(lines[1], ">") {
		t.Fatalf("preview kept a quote marker: %q", lines[1])
	}
	if !strings.Contains(lines[1], "wxxxa") {
		t.Fatalf("first preview = %q, want the start of the text", lines[1])
	}
	// Quote lines then blank filler. The preview runs until a line with no words.
	var quote []string
	for _, ln := range lines[1:] {
		if strings.TrimSpace(strings.TrimPrefix(ln, "▌")) == "" {
			break
		}
		quote = append(quote, ln)
	}
	if len(quote) != messages.QuotedPreviewLines {
		t.Fatalf("preview lines = %d, want %d:\n%s", len(quote), messages.QuotedPreviewLines, strings.Join(lines, "\n"))
	}
	if col := textColumn(quote[0]); col != textColumn(quote[1]) {
		t.Fatalf("continuation column %d, first text column %d\n%s\n%s", textColumn(quote[1]), col, quote[0], quote[1])
	}
	if !strings.Contains(quote[len(quote)-1], "…") {
		t.Fatalf("capped preview did not ellipsize: %q", quote[len(quote)-1])
	}
	if strings.Contains(strings.Join(quote, "\n"), "tailtoken") {
		t.Fatalf("cap leaked the tail:\n%s", strings.Join(quote, "\n"))
	}
	for _, ln := range append([]string{lines[0]}, quote...) {
		if w := lipgloss.Width(ln); w != 28 {
			t.Fatalf("line width %d, want 28: %q", w, ln)
		}
	}
}

func TestView_ResizeRewraps(t *testing.T) {
	m := New()
	m.SetRows([]draftlist.Row{{Destination: "#general", Age: "5m", Preview: longPreview(8)}})
	wide := plainLines(m.View(8, 80))
	if strings.Contains(wide[0], "wxxxa") || !strings.Contains(wide[1], "wxxxa") {
		t.Fatalf("wide card header %q body %q, want the preview under the header", wide[0], wide[1])
	}
	narrow := plainLines(m.View(8, 24))
	if strings.Contains(narrow[0], "wxxxa") {
		t.Fatalf("narrow header still holds the preview: %q", narrow[0])
	}
	if strings.Contains(narrow[1], ">") || !strings.Contains(narrow[1], "wxxxa") {
		t.Fatalf("narrow preview = %q, want the wrapped text without a quote marker", narrow[1])
	}
}

func TestView_MixedHeightsKeepTheSelectedRowVisible(t *testing.T) {
	m := New()
	rows := []draftlist.Row{{Destination: "only-a", Age: "1m", Preview: "short"}}
	rows = append(rows, draftlist.Row{Destination: "tall", Age: "2m", Preview: longPreview(30)})
	rows = append(rows, draftlist.Row{Destination: "only-c", Age: "3m", Preview: "endtoken"})
	m.SetRows(rows)
	m.GoToBottom()
	out := strings.Join(plainLines(m.View(6, 24)), "\n")
	if !strings.Contains(out, "only-c") || !strings.Contains(out, "endtoken") {
		t.Fatalf("selected row is not fully visible:\n%s", out)
	}
	if strings.Contains(out, "only-a") {
		t.Fatalf("the first row stayed on screen:\n%s", out)
	}
}

func TestView_ScrollThenMoveKeepsSelection(t *testing.T) {
	m := New()
	rows := make([]draftlist.Row, 6)
	for i := range rows {
		preview := "short"
		if i == 2 {
			preview = longPreview(30)
		}
		rows[i] = draftlist.Row{Destination: "ch-" + string(rune('a'+i)), Age: "1m", Preview: preview}
	}
	m.SetRows(rows)
	_ = m.View(8, 30)
	m.ScrollDown(12)
	if i, _ := m.Selected(); i != 0 {
		t.Fatalf("scroll moved selection to %d", i)
	}
	if m.list.Offset() == 0 {
		t.Fatal("ScrollDown left the viewport at the top")
	}
	m.MoveDown()
	m.MoveDown()
	back := strings.Join(plainLines(m.View(8, 30)), "\n")
	if !strings.Contains(back, "ch-c") {
		t.Fatalf("selection move did not bring the tall row back:\n%s", back)
	}
	start := m.list.Start(2)
	end := start + m.list.Height(2)
	if start < m.list.Offset() {
		t.Fatalf("selected start %d is above yOffset %d", start, m.list.Offset())
	}
	if m.list.Height(2) <= 8 && end > m.list.Offset()+8 {
		t.Fatalf("selected row [%d,%d) does not fit in the viewport at %d", start, end, m.list.Offset())
	}
}

func TestClickAt_WrappedPreviewLine(t *testing.T) {
	m := New()
	m.SetRows([]draftlist.Row{
		{Destination: "first", Age: "1m", Preview: longPreview(20)},
		{Destination: "second", Age: "2m", Preview: "zzz-target"},
	})
	lines := plainLines(m.View(16, 28))
	if !m.ClickAt(1) {
		t.Fatal("click on the wrapped preview missed")
	}
	if i, _ := m.Selected(); i != 0 {
		t.Fatalf("preview click selected %d, want the first row", i)
	}
	y := -1
	for i, ln := range lines {
		if strings.Contains(ln, "zzz-target") {
			y = i
			break
		}
	}
	if y < 0 {
		t.Fatalf("second row is not visible:\n%s", strings.Join(lines, "\n"))
	}
	if !m.ClickAt(y) {
		t.Fatal("click on the second row missed")
	}
	if i, _ := m.Selected(); i != 1 {
		t.Fatalf("second-row click selected %d", i)
	}
	if m.ClickAt(len(lines)) {
		t.Fatal("click past the list hit")
	}
}

func TestRenderRow_SelectionHighlightCoversWrappedLines(t *testing.T) {
	m := New()
	m.SetFocused(true)
	m.SetRows([]draftlist.Row{{Destination: "#general", Age: "5m ago", Preview: longPreview(20)}})
	on := ansi.Strip(m.View(12, 28))
	m.SetFocused(false)
	// A focused and unfocused selection both cover every content line.
	lines := strings.Split(on, "\n")
	content := 0
	for _, ln := range lines {
		if strings.TrimSpace(strings.TrimPrefix(ln, "▌")) == "" {
			break
		}
		content++
		if !strings.Contains(ln, "▌") {
			t.Fatalf("selected line has no ▌ bar: %q", ln)
		}
		if strings.Contains(ln, ">") {
			t.Fatalf("draft preview still has a quote marker: %q", ln)
		}
	}
	if content < 3 {
		t.Fatalf("wrapped card has %d content lines:\n%s", content, on)
	}
}

func textColumn(line string) int {
	line = strings.TrimPrefix(line, "▌")
	i := 0
	for i < len(line) && line[i] == ' ' {
		i++
	}
	return i
}
