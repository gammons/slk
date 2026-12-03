package threadsview

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/gammons/slk/internal/cache"
	"github.com/gammons/slk/internal/config"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/styles"
)

func longParent(n int) string {
	words := make([]string, n)
	for i := range words {
		words[i] = "w" + strings.Repeat("x", 3) + string(rune('a'+(i%26)))
	}
	return strings.Join(words, " ")
}

func summary(name, text string) cache.ThreadSummary {
	return cache.ThreadSummary{
		ChannelID: name, ChannelName: name, ChannelType: "channel",
		ThreadTS: name + ".0", ParentUserID: "U1", ParentText: text,
		ParentTS: "1700000000.000000", ReplyCount: 2,
		LastReplyTS: "1700000100.000000", LastReplyBy: "U2",
	}
}

func plainLines(view string) []string {
	return strings.Split(ansi.Strip(view), "\n")
}

// footerAt is the line of the first card's "N replies" footer.
func footerAt(lines []string) int {
	for i, ln := range lines {
		if strings.Contains(ln, "replies") || strings.Contains(ln, "reply") {
			return i
		}
	}
	return -1
}

func TestView_ShortPreviewStaysOneLine(t *testing.T) {
	m := New(map[string]string{"U1": "alice"}, "USELF")
	m.SetSummaries([]cache.ThreadSummary{summary("general", "hello world")})
	lines := plainLines(m.View(12, 60))
	foot := footerAt(lines)
	if foot != 2 {
		t.Fatalf("footer on line %d, want 2 (header, one preview, footer):\n%s", foot, strings.Join(lines, "\n"))
	}
	if !strings.Contains(lines[1], "hello world") {
		t.Fatalf("preview line = %q, want the full text", lines[1])
	}
	if strings.Contains(lines[1], ">") {
		t.Fatalf("preview kept a quote marker: %q", lines[1])
	}
	if strings.Contains(lines[1], "…") {
		t.Fatalf("short preview was ellipsized: %q", lines[1])
	}
}

func TestView_LongPreviewWrapsUpToTheCap(t *testing.T) {
	m := New(map[string]string{"U1": "alice", "U2": "bob"}, "USELF")
	text := longParent(40) + " tailtoken"
	m.SetSummaries([]cache.ThreadSummary{summary("general", text)})
	lines := plainLines(m.View(20, 28))
	foot := footerAt(lines)
	// header + QuotedPreviewLines + footer
	if foot != 1+messages.QuotedPreviewLines {
		t.Fatalf("footer on line %d, want %d wrapped preview lines:\n%s", foot, messages.QuotedPreviewLines, strings.Join(lines, "\n"))
	}
	if strings.Contains(lines[1], ">") {
		t.Fatalf("preview kept a quote marker: %q", lines[1])
	}
	if !strings.Contains(lines[1], "wxxxa") {
		t.Fatalf("first preview dropped the start of the message: %q", lines[1])
	}
	// The continuation starts in the same column as the first line of text.
	if col := textColumn(lines[1]); col != textColumn(lines[2]) {
		t.Fatalf("continuation column %d, first text column %d\n%s\n%s", textColumn(lines[2]), col, lines[1], lines[2])
	}
	last := lines[foot-1]
	if !strings.Contains(last, "…") {
		t.Fatalf("capped preview did not ellipsize: %q", last)
	}
	body := strings.Join(lines[1:foot], "\n")
	if strings.Contains(body, "tailtoken") {
		t.Fatalf("cap leaked the tail of the message:\n%s", body)
	}
	for _, ln := range lines[:foot] {
		if w := lipgloss.Width(ln); w != 28 {
			t.Fatalf("line width %d, want 28: %q", w, ln)
		}
	}
}

func TestView_NewlineFoldsIntoTheWrap(t *testing.T) {
	m := New(nil, "USELF")
	m.SetSummaries([]cache.ThreadSummary{summary("general", "hello\nworld")})
	lines := plainLines(m.View(8, 60))
	if footerAt(lines) != 2 {
		t.Fatalf("a short folded message grew past one preview line:\n%s", strings.Join(lines, "\n"))
	}
	if !strings.Contains(lines[1], "hello world") {
		t.Fatalf("preview = %q, want the newline folded to a space", lines[1])
	}
}

func TestView_ResizeRewrapsAndKeepsSelectionVisible(t *testing.T) {
	m := New(map[string]string{"U1": "alice"}, "USELF")
	m.SetSummaries([]cache.ThreadSummary{
		summary("only-a", "short"),
		summary("target", longParent(12)),
		summary("only-c", "short"),
	})
	m.MoveDown() // target
	wide := plainLines(m.View(10, 80))
	if footer := footerAt(wide); footer != 2 {
		t.Fatalf("wide preview wrapped (footer line %d), want one line", footer)
	}
	narrow := plainLines(m.View(6, 24))
	if !strings.Contains(strings.Join(narrow, "\n"), "target") {
		t.Fatalf("resize dropped the selected card:\n%s", strings.Join(narrow, "\n"))
	}
	if strings.Contains(strings.Join(narrow, "\n"), "only-a") {
		t.Fatalf("resize left the card above the selection on screen:\n%s", strings.Join(narrow, "\n"))
	}
	// The narrow width wraps the preview that fit on one line at width 80.
	foot := -1
	for i, ln := range narrow {
		if strings.Contains(ln, "target") {
			// footer is the next "replies" after this header
			for j := i + 1; j < len(narrow); j++ {
				if strings.Contains(narrow[j], "replies") {
					foot = j - i
					break
				}
			}
			break
		}
	}
	if foot < 3 {
		t.Fatalf("narrow rewrap span %d, want header + multiple preview lines + footer:\n%s", foot, strings.Join(narrow, "\n"))
	}
}

func TestView_MixedHeightsKeepTheSelectedCardVisible(t *testing.T) {
	m := New(map[string]string{"U1": "alice"}, "USELF")
	m.SetSummaries([]cache.ThreadSummary{
		summary("only-a", "short"),
		summary("tall", longParent(30)),
		summary("only-c", "endtoken"),
	})
	m.GoToBottom()
	out := strings.Join(plainLines(m.View(6, 24)), "\n")
	if !strings.Contains(out, "only-c") || !strings.Contains(out, "endtoken") {
		t.Fatalf("selected short card is not fully visible:\n%s", out)
	}
	if strings.Contains(out, "only-a") {
		t.Fatalf("card above the tall one stayed on screen:\n%s", out)
	}
}

func TestView_ScrollThenMoveKeepsSelection(t *testing.T) {
	m := New(nil, "USELF")
	var rows []cache.ThreadSummary
	for i := 0; i < 6; i++ {
		text := "short"
		if i == 2 {
			text = longParent(30)
		}
		rows = append(rows, summary("ch-"+string(rune('a'+i)), text))
	}
	m.SetSummaries(rows)
	_ = m.View(8, 30)
	m.ScrollDown(15)
	if m.SelectedIndex() != 0 {
		t.Fatalf("scroll moved selection to %d", m.SelectedIndex())
	}
	scrolled := m.View(8, 30)
	if m.yOffset == 0 {
		t.Fatal("ScrollDown left the viewport at the top")
	}
	// A pure scroll may move the selection off screen. The next move
	// snaps it back.
	m.MoveDown()
	m.MoveDown() // the tall card
	back := strings.Join(plainLines(m.View(8, 30)), "\n")
	if !strings.Contains(back, "ch-c") {
		t.Fatalf("selection move did not bring the tall card back:\nscroll was:\n%s\n\nnow:\n%s", ansi.Strip(scrolled), back)
	}
	start := m.cards.starts[m.selected]
	end := start + m.cards.heights[m.selected]
	if start < m.yOffset {
		t.Fatalf("selected start %d is above yOffset %d", start, m.yOffset)
	}
	if m.cards.heights[m.selected] <= 8 && end > m.yOffset+8 {
		t.Fatalf("selected card [%d,%d) does not fit in the viewport at %d", start, end, m.yOffset)
	}
}

func TestClickAt_WrappedLinesAndSeparator(t *testing.T) {
	m := New(nil, "USELF")
	m.SetSummaries([]cache.ThreadSummary{
		summary("first", longParent(20)),
		summary("second", "short"),
	})
	_ = m.View(20, 28)
	lay := m.cards
	if lay.heights[0] <= cardContentLines {
		t.Fatalf("first card height %d, want a wrapped preview", lay.heights[0])
	}
	if !m.ClickAt(lay.starts[0] + lay.heights[0] - 1) {
		t.Fatal("click on the last line of a wrapped card missed")
	}
	if m.SelectedIndex() != 0 {
		t.Fatalf("footer click selected %d", m.SelectedIndex())
	}
	mid := lay.starts[0] + 2 // a continuation of the preview
	if !m.ClickAt(mid) {
		t.Fatal("click on a wrapped preview line missed")
	}
	sep := lay.starts[0] + lay.heights[0]
	if m.ClickAt(sep) {
		t.Fatal("click on the separator between variable-height cards hit")
	}
	if !m.ClickAt(lay.starts[1]) {
		t.Fatal("click on the next card missed")
	}
	if m.SelectedIndex() != 1 {
		t.Fatalf("second card click selected %d", m.SelectedIndex())
	}
}

func TestRenderCard_SelectionHighlightCoversWrappedLines(t *testing.T) {
	m := New(map[string]string{"U1": "alice"}, "USELF")
	m.SetFocused(true)
	s := summary("general", longParent(20))
	on := m.renderCard(s, 28, true)
	off := m.renderCard(s, 28, false)
	if len(on) <= cardContentLines || len(on) != len(off) {
		t.Fatalf("wrapped card lines selected=%d unselected=%d", len(on), len(off))
	}
	for i := range on {
		if on[i] == off[i] {
			t.Fatalf("line %d is identical with and without selection", i)
		}
		if !strings.Contains(ansi.Strip(on[i]), "▌") {
			t.Fatalf("selected line %d has no ▌ bar: %q", i, ansi.Strip(on[i]))
		}
	}
}

// textColumn is the column where the preview words start, after the
// border and the shared indent.
func textColumn(line string) int {
	line = strings.TrimPrefix(line, "▌")
	i := 0
	for i < len(line) && line[i] == ' ' {
		i++
	}
	return i
}

func TestPatchUserName_BareUserLinkRemeasures(t *testing.T) {
	m := New(nil, "USELF")
	m.SetSummaries([]cache.ThreadSummary{summary("general", "hello <slack://user?id=U9>")})
	_ = m.View(8, 24)
	if m.cards.heights[0] != cardContentLines {
		t.Fatalf("unresolved id height %d, want one preview line", m.cards.heights[0])
	}
	gen := m.layoutGen
	m.PatchUserName("U9", "supercalifragilistic")
	if m.layoutGen == gen {
		t.Fatal("a bare slack://user link did not mark the preview stale")
	}
	out := ansi.Strip(m.View(8, 24))
	if !strings.Contains(out, "supercalifragilistic") {
		t.Fatalf("resolved name missing:\n%s", out)
	}
	if m.cards.heights[0] <= cardContentLines {
		t.Fatalf("height %d, the longer name should wrap the preview", m.cards.heights[0])
	}
}

func TestPatchUserName_LabeledUserLinkKeepsPreviewGeometry(t *testing.T) {
	m := New(nil, "USELF")
	m.SetSummaries([]cache.ThreadSummary{summary("general", "hello <slack://user?id=U9|@Ada>")})
	_ = m.View(8, 40)
	gen := m.layoutGen
	m.PatchUserName("U9", "supercalifragilistic")
	if m.layoutGen != gen {
		t.Fatal("a labeled slack://user link changed the preview geometry")
	}
	if !strings.Contains(ansi.Strip(m.View(8, 40)), "@Ada") {
		t.Fatal("the link label was replaced by the resolved name")
	}
}

func TestPreviewLines_FollowTheme(t *testing.T) {
	styles.Apply("dark", config.Theme{})
	t.Cleanup(func() { styles.Apply("dark", config.Theme{}) })
	m := New(nil, "USELF")
	s := summary("general", "hello `code` and *bold words here*")
	before := strings.Join(m.previewLines(s, 24), "\n")
	styles.Apply("light", config.Theme{})
	after := strings.Join(m.previewLines(s, 24), "\n")
	if after == before {
		t.Fatal("preview kept the previous theme's colors")
	}
}

func TestPatchUserName_AuthorOnlyKeepsPreviewGeometry(t *testing.T) {
	m := New(nil, "USELF")
	m.SetSummaries([]cache.ThreadSummary{summary("general", "hello world")})
	_ = m.View(8, 40)
	gen := m.layoutGen
	m.PatchUserName("U1", "a-very-long-author-name")
	if m.layoutGen != gen {
		t.Fatal("an author name changed the preview geometry")
	}
}

func TestRenderCard_WrappedBoldSurvivesEachLine(t *testing.T) {
	m := New(nil, "USELF")
	s := summary("general", "*alpha beta gamma delta epsilon zeta*")
	lines := m.renderCard(s, 22, false)
	if len(lines) <= cardContentLines {
		t.Fatalf("bold message did not wrap: %d lines", len(lines))
	}
	// Drop the header and the footer. Every preview line keeps bold,
	// because each is drawn through its own style reset.
	for i, ln := range lines[1 : len(lines)-1] {
		if !strings.Contains(ln, "\x1b[1m") && !strings.Contains(ln, "\x1b[1;") {
			t.Fatalf("preview line %d lost bold: %q", i, ln)
		}
	}
}
