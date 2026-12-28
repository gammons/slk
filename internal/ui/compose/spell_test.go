package compose

import (
	"math/rand"
	"slices"
	"strings"
	"testing"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/gammons/slk/internal/spell"
	"github.com/gammons/slk/internal/spell/words"
	"github.com/gammons/slk/internal/ui/mentionpicker"
)

// fakeSpell holds the misspelled words.
type fakeSpell map[string]bool

func (f fakeSpell) Misspelled(word string) bool { return f[word] }

var typos = fakeSpell{"helo": true, "wrold": true}

// underlined returns the runs of underlined text in a view, row by row.
func underlined(view string) []string {
	var out []string
	for _, line := range strings.Split(view, "\n") {
		on, run := false, ""
		flush := func() {
			if run != "" {
				out = append(out, run)
			}
			run = ""
		}
		for line != "" {
			if rest, ok := strings.CutPrefix(line, "\x1b["); ok {
				if end := strings.IndexFunc(rest, func(r rune) bool { return r >= '@' && r <= '~' }); end >= 0 {
					if rest[end] == 'm' {
						on = underlineAfter(rest[:end], on)
					}
					line = rest[end+1:]
					continue
				}
			}
			r := []rune(line)[0]
			if on {
				run += string(r)
			} else {
				flush()
			}
			line = line[len(string(r)):]
		}
		flush()
	}
	return out
}

// underlineAfter is whether text is underlined after an SGR sequence.
func underlineAfter(params string, on bool) bool {
	ps := strings.Split(params, ";")
	for i := 0; i < len(ps); i++ {
		switch p := ps[i]; {
		case p == "" || p == "0" || p == "24" || p == "4:0":
			on = false
		case p == "4" || strings.HasPrefix(p, "4:"):
			on = true
		case (p == "38" || p == "48" || p == "58") && i+1 < len(ps):
			if ps[i+1] == "2" {
				i += 4
			} else {
				i += 2
			}
		}
	}
	return on
}

// spellBox is a composer width columns wide holding text, cursor at its
// end, with typos underlined.
func spellBox(t *testing.T, width int, text string) *Model {
	t.Helper()
	m := New("general")
	m.SetWidth(width)
	m.SetSpelling(typos, false)
	m.SetValue(text)
	m.autoGrow()
	return &m
}

func assertUnderlined(t *testing.T, view string, want ...string) {
	t.Helper()
	if got := underlined(view); !slices.Equal(got, want) {
		t.Errorf("underlined %q, want %q\n%s", got, want, ansi.Strip(view))
	}
}

func TestWrapRunesMatchesTextarea(t *testing.T) {
	pieces := []string{"helo", "wrold", "日本", "🎉", "👨‍👩‍👧", "a", "the", "café", "ok.",
		"supercalifragilisticexpialidocious", "   ", "\n"}
	r := rand.New(rand.NewSource(1))
	for range 2000 {
		var b strings.Builder
		for range 1 + r.Intn(40) {
			b.WriteString(pieces[r.Intn(len(pieces))])
			if r.Intn(3) > 0 {
				b.WriteByte(' ')
			}
		}
		text, width := b.String(), 8+r.Intn(40)

		ta := textarea.New()
		ta.ShowLineNumbers = false
		ta.Prompt = ""
		ta.MaxHeight = 1000
		ta.SetWidth(width)
		ta.SetHeight(400)
		ta.SetValue(text)
		var want []string
		for _, row := range strings.Split(ansi.Strip(ta.View()), "\n") {
			want = append(want, strings.TrimRight(row, " "))
		}

		var got []string
		for _, line := range strings.Split(text, "\n") {
			for _, row := range wrapRunes([]rune(line), width) {
				// A wide character can overflow its row by a column; the
				// textarea's viewport cuts it off.
				got = append(got, strings.TrimRight(ansi.Truncate(string(row), width, ""), " "))
			}
		}
		if len(got) > len(want) || !slices.Equal(got, want[:len(got)]) || strings.Join(want[len(got):], "") != "" {
			t.Fatalf("width %d, text %q:\n got %q\nwant %q", width, text, got, want[:min(len(want), len(got)+2)])
		}
	}
}

func TestUnderlinesMisspelledWords(t *testing.T) {
	m := spellBox(t, 60, "helo there wrold ok")
	assertUnderlined(t, m.View(60, false), "helo", "wrold")
}

func TestWordAtCursorIsNotMarked(t *testing.T) {
	m := spellBox(t, 60, "helo wrold")
	m.Focus()
	assertUnderlined(t, m.View(60, true), "helo")

	*m, _ = m.Update(tea.KeyPressMsg{Code: ' ', Text: " "})
	assertUnderlined(t, m.View(60, true), "helo", "wrold")

	m.MoveCursorToStart()
	assertUnderlined(t, m.View(60, true), "wrold")
	assertUnderlined(t, m.View(60, false), "helo", "wrold")
}

func TestUnderlineFollowsWrapAndScroll(t *testing.T) {
	m := spellBox(t, 60, strings.TrimSuffix(strings.Repeat("some words before helo and after\n", 40), "\n"))
	for _, width := range []int{60, 24, 45} {
		m.SetWidth(width)
		m.autoGrow()
		view := m.View(width, false)
		visible := strings.Count(ansi.Strip(view), "helo")
		if visible == 0 || visible == 40 {
			t.Fatalf("width %d shows helo %d times; the box should be scrolled", width, visible)
		}
		want := slices.Repeat([]string{"helo"}, visible)
		assertUnderlined(t, view, want...)
	}
}

func TestWordSplitAcrossRows(t *testing.T) {
	long := strings.Repeat("wrng", 12)
	m := New("general")
	m.SetWidth(25)
	m.SetSpelling(fakeSpell{long: true}, false)
	m.SetValue("ok " + long + " ok")
	got := underlined(m.View(25, false))
	if len(got) < 2 || strings.Join(got, "") != long {
		t.Errorf("underlined %q, want the parts of %q", got, long)
	}
}

func TestWideCharactersBeforeWord(t *testing.T) {
	m := spellBox(t, 60, "日本 🎉 👨‍👩‍👧 helo")
	assertUnderlined(t, m.View(60, false), "helo")
}

// The textarea draws every kind of space as an ASCII one, which takes
// fewer bytes and, for the ideographic space, fewer columns.
func TestUnicodeSpaces(t *testing.T) {
	for name, space := range map[string]string{
		"non-breaking": "\u00a0",
		"em":           "\u2003",
		"ideographic":  "\u3000",
	} {
		t.Run(name, func(t *testing.T) {
			m := spellBox(t, 60, "helo"+space+space+"wrold\nthere"+space+"helo")
			if !strings.Contains(m.Value(), space) {
				t.Fatal("the textarea did not keep the space")
			}
			assertUnderlined(t, m.View(60, false), "helo", "wrold", "helo")

			m = spellBox(t, 20, strings.Repeat("some"+space+"helo ", 6)+"\nwrold")
			m.SetValue(m.Value()) // sizes the box to show every row
			assertUnderlined(t, m.View(20, false), "helo", "helo", "helo", "helo", "helo", "helo", "wrold")
		})
	}
}

func TestWordCellsCoverEveryWord(t *testing.T) {
	pieces := []string{"helo", "wrold", "日本", "🎉", "👨‍👩‍👧", "café", "a", "\xff",
		"supercalifragilisticexpialidocious", "\n", "\u00a0", "\u2003", "\u3000", "\t", " "}
	r := rand.New(rand.NewSource(1))
	for range 5000 {
		var b strings.Builder
		for range 1 + r.Intn(40) {
			b.WriteString(pieces[r.Intn(len(pieces))])
			if r.Intn(2) > 0 {
				b.WriteByte(' ')
			}
		}
		text, width := b.String(), 5+r.Intn(40)
		ws := words.Split(text)
		got := make([]string, len(ws))
		for _, c := range wordCells(text, width, ws) {
			got[c.Word] += c.Text
		}
		for i, w := range ws {
			if got[i] != w.Text {
				t.Fatalf("width %d, text %q: word %d is drawn as %q, want %q", width, text, i, got[i], w.Text)
			}
		}
	}
}

func TestSpellingChangesOnlyStyle(t *testing.T) {
	const text = "helo 日本 wrold\n\nand a much longer line that has to wrap, helo there"
	for _, focused := range []bool{false, true} {
		plain := New("general")
		plain.SetWidth(30)
		plain.SetValue(text)
		plain.autoGrow()
		want := plain.View(30, focused)

		m := spellBox(t, 30, text)
		got := m.View(30, focused)
		if got == want {
			t.Errorf("focused %v: nothing was underlined", focused)
		}
		if ansi.Strip(got) != ansi.Strip(want) {
			t.Errorf("focused %v: spelling changed the text:\n%s\nwant\n%s", focused, ansi.Strip(got), ansi.Strip(want))
		}
		m.SetSpelling(nil, false)
		if m.View(30, focused) != want {
			t.Errorf("focused %v: the view differs with spelling off", focused)
		}
	}
}

func TestUnderlineStyle(t *testing.T) {
	m := spellBox(t, 60, "helo there")
	if v := m.View(60, false); !strings.Contains(v, "4:3") || !strings.Contains(v, "58;") {
		t.Errorf("curly underline is not curly and coloured: %q", v)
	}
	m.SetSpelling(typos, true)
	v := m.View(60, false)
	assertUnderlined(t, v, "helo")
	// Terminals that don't know these read them as other attributes.
	if strings.Contains(v, "4:3") || strings.Contains(v, "58;") {
		t.Errorf("plain underline uses curly or colour codes: %q", v)
	}
}

func TestWorkspaceNamesAreAccepted(t *testing.T) {
	m := New("general")
	m.SetWidth(80)
	m.SetSpelling(fakeSpell{"grant": true, "Ammnos": true, "Ammnos's": true, "Ammnos’s": true, "gammnos": true}, false)
	m.SetUsers([]mentionpicker.User{{ID: "U1", DisplayName: "Grant Ammnos", Username: "gammnos"}})
	m.SetValue("grant Ammnos Ammnos's Ammnos’s gammnos")
	assertUnderlined(t, m.View(80, false))

	m.SetUsers([]mentionpicker.User{{ID: "U2", DisplayName: "Grant Smith"}})
	assertUnderlined(t, m.View(80, false), "Ammnos", "Ammnos's", "Ammnos’s", "gammnos")
}

// flagAll reports every word misspelled except the ones it holds.
type flagAll map[string]bool

func (f flagAll) Misspelled(word string) bool { return !f[word] }

func TestHyphenAndApostropheNamesAreAccepted(t *testing.T) {
	m := New("general")
	m.SetWidth(120)
	m.SetSpelling(flagAll{"approved": true}, false)
	m.SetUsers([]mentionpicker.User{
		{ID: "U1", DisplayName: "Anna Kowalczyk-Nowak"},
		{ID: "U2", DisplayName: "Jean-Luc Picard"},
		{ID: "U3", DisplayName: "Rory D'angelo"},
		{ID: "U4", DisplayName: "Siobhan O’brien"},
	})
	m.SetValue("Kowalczyk-Nowak Nowak Jean-Luc Jean-Luc's D'angelo D’angelo D’angelo’s O'brien Anna-approved")
	assertUnderlined(t, m.View(120, false))

	// A name does not excuse a typo next to it.
	m.SetValue("Anna-aproved well-knwn")
	assertUnderlined(t, m.View(120, false), "Anna-aproved", "well-knwn")
}

func TestSlowCheckerDoesNotBlockView(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	slow := spell.NewAsync(func(string) bool { <-release; return false }, func() {})
	m := New("general")
	m.SetWidth(80)
	m.SetSpelling(slow, false)
	m.SetValue(strings.Repeat("helo wrold ", 3600))
	assertUnderlined(t, m.View(80, false))
}
