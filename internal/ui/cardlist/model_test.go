package cardlist

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/gammons/slk/internal/ui/messages"
)

func plain(view string) []string { return strings.Split(ansi.Strip(view), "\n") }

func TestView_BlankLineBetweenCardsAndNoQuoteMarker(t *testing.T) {
	var m Model
	items := []Item{
		{Key: "a", Body: "hello there"},
		{Key: "b", Body: "later", HasFooter: true},
	}
	m.SetSource(len(items), false, func(i int) Item { return items[i] },
		func(i, _ int, _ bool) string { return "card-" + string(rune('a'+i)) },
		func(i, _ int, _ bool) string { return "footer" })
	m.Note(1, 0)
	lines := plain(m.View(10, 40, 0, true))
	if !strings.Contains(lines[0], "card-a") || strings.Contains(lines[0], "hello") {
		t.Fatalf("header = %q", lines[0])
	}
	if !strings.Contains(lines[1], "hello there") || strings.Contains(lines[1], ">") {
		t.Fatalf("body = %q, want the text and no quote marker", lines[1])
	}
	if strings.TrimSpace(lines[2]) != "" {
		t.Fatalf("separator = %q, want a blank line", lines[2])
	}
	if !strings.Contains(lines[3], "card-b") {
		t.Fatalf("next header = %q", lines[3])
	}
}

func TestView_WrapsToTheSharedCap(t *testing.T) {
	var m Model
	words := make([]string, 40)
	for i := range words {
		words[i] = "word" + string(rune('a'+(i%26)))
	}
	body := strings.Join(words, " ")
	m.SetSource(1, false, func(int) Item { return Item{Key: "k", Body: body} },
		func(int, int, bool) string { return "head" }, nil)
	m.Note(1, 0)
	lines := plain(m.View(12, 20, 0, false))
	// header + at most QuotedPreviewLines body lines, then blank filler.
	bodyLines := 0
	for _, ln := range lines[1:] {
		if strings.TrimSpace(strings.TrimPrefix(ln, "▌")) == "" {
			break
		}
		bodyLines++
		if strings.Contains(ln, ">") {
			t.Fatalf("quote marker in %q", ln)
		}
	}
	if bodyLines != messages.QuotedPreviewLines {
		t.Fatalf("body lines = %d, want %d\n%s", bodyLines, messages.QuotedPreviewLines, strings.Join(lines, "\n"))
	}
	if !strings.Contains(lines[bodyLines], "…") {
		t.Fatalf("last body line %q, want an ellipsis", lines[bodyLines])
	}
}

func TestWrapCache_ReplacesBodyAndDropsRemovedRows(t *testing.T) {
	var m Model
	items := []Item{{Key: "d1", Body: strings.Repeat("alpha ", 30)}}
	set := func(n int) {
		m.SetSource(n, false, func(i int) Item {
			if i >= len(items) {
				return Item{}
			}
			return items[i]
		}, func(int, int, bool) string { return "h" }, nil)
	}
	set(1)
	m.Note(1, 0)
	_ = m.View(8, 20, 0, false)
	if len(m.wraps) != 1 {
		t.Fatalf("entries = %d, want 1", len(m.wraps))
	}
	items[0].Body = strings.Repeat("beta ", 30)
	m.Note(2, 0)
	_ = m.View(8, 20, 0, false)
	if len(m.wraps) != 1 {
		t.Fatalf("an edit stored %d entries, want 1", len(m.wraps))
	}
	if m.wraps["d1"].body != items[0].Body {
		t.Fatal("cache kept the previous preview")
	}
	set(0)
	if len(m.wraps) != 0 {
		t.Fatalf("clearing the list left %d cached previews", len(m.wraps))
	}
}

func TestClickAt_SeparatorMisses(t *testing.T) {
	var m Model
	m.SetSource(2, true, func(i int) Item {
		return Item{Key: string(rune('a' + i)), Body: "text", HasFooter: true}
	}, func(i, _ int, _ bool) string { return "h" }, func(int, int, bool) string { return "f" })
	m.Note(1, 0)
	_ = m.View(12, 30, 0, true)
	// header, body, footer, blank, next card.
	if _, hit := m.ClickAt(3); hit {
		t.Fatal("separator click hit a card")
	}
	if idx, hit := m.ClickAt(4); !hit || idx != 1 {
		t.Fatalf("next card click = %d %v", idx, hit)
	}
}
