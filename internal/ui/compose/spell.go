package compose

import (
	"image/color"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/mattn/go-runewidth"
	"github.com/rivo/uniseg"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/spell/words"
	"github.com/gammons/slk/internal/ui/mentionpicker"
	"github.com/gammons/slk/internal/ui/styles"
)

// spelling is what drawing the underlines needs. The Model holds it by
// pointer, because View works on a copy of the Model and fills the caches.
type spelling struct {
	svc   core.SpellService
	plain bool

	// The words of text and where they are drawn when wrapped at width.
	text  string
	width int
	words []words.Word
	cells []cellSpan

	// names are the words of the workspace's people, lowercased; nil
	// means rebuild.
	names map[string]bool
}

// cellSpan is the part of a word drawn on one wrapped row. Row counts
// from the top of the text, Start and End are display columns, and Word
// is the word's index.
type cellSpan struct {
	Row, Start, End int
	Text            string
	Word            int
}

// SetSpelling underlines the words svc reports misspelled; nil turns it
// off. The underline is curly and in the error colour, or plain for
// terminals that draw neither.
func (m *Model) SetSpelling(svc core.SpellService, plain bool) {
	if svc == nil {
		m.spelling = nil
	} else {
		m.spelling = &spelling{svc: svc, plain: plain}
	}
	m.dirty()
}

// drawSpelling underlines the misspelled words in view, the drawn
// textarea on background bg. The word at the cursor of a focused composer
// is left alone: it is probably still being typed.
func (m Model) drawSpelling(view string, bg color.Color, focused bool) string {
	sp := m.spelling
	if sp == nil {
		return view
	}
	sp.layOut(m.input.Value(), m.input.Width())
	if len(sp.words) == 0 {
		return view
	}
	if sp.names == nil {
		sp.names = nameWords(m.users)
	}

	cursor := -1
	if focused {
		cursor = m.cursorPosition()
	}
	bad := make([]bool, len(sp.words))
	for i, w := range sp.words {
		if w.Start <= cursor && cursor <= w.End {
			continue
		}
		bad[i] = sp.misspelled(w.Text)
	}

	style := lipgloss.NewStyle().Foreground(styles.TextPrimary).Background(bg)
	if sp.plain {
		// No colour: older terminals read its code as other attributes.
		style = style.Underline(true)
	} else {
		style = style.UnderlineStyle(lipgloss.UnderlineCurly).UnderlineColor(styles.Error)
	}

	rows := strings.Split(view, "\n")
	ranges := make([][]lipgloss.Range, len(rows))
	top := m.input.ScrollYOffset()
	for _, c := range sp.cells {
		row := c.Row - top
		if !bad[c.Word] || row < 0 || row >= len(rows) {
			continue
		}
		// Never style cells that turn out to hold something else.
		if ansi.Strip(ansi.Cut(rows[row], c.Start, c.End)) != c.Text {
			continue
		}
		ranges[row] = append(ranges[row], lipgloss.NewRange(c.Start, c.End, style))
	}
	for i, r := range ranges {
		rows[i] = lipgloss.StyleRanges(rows[i], r...)
	}
	return strings.Join(rows, "\n")
}

// misspelled reports whether to mark word, which may be or hold a name.
func (sp *spelling) misspelled(word string) bool {
	// "Jean-Luc", "Anna-approved": the parts that aren't names have to be
	// words.
	parts := strings.Split(word, "-")
	rest := slices.DeleteFunc(slices.Clone(parts), func(p string) bool { return sp.names[nameKey(p)] })
	if len(rest) == len(parts) {
		return sp.svc.Misspelled(word)
	}
	return slices.ContainsFunc(rest, sp.svc.Misspelled)
}

// layOut finds the words of text and their cells, unless it already has.
func (sp *spelling) layOut(text string, width int) {
	if sp.text == text && sp.width == width {
		return
	}
	if sp.text != text {
		sp.words = words.Split(text)
	}
	sp.text, sp.width = text, width
	sp.cells = wordCells(text, width, sp.words)
}

// wordCells returns where the textarea draws each of ws, the words of
// text in order, when it wraps at width.
func wordCells(text string, width int, ws []words.Word) []cellSpan {
	var out []cellSpan
	row, lineStart, next := 0, 0, 0
	for _, line := range strings.Split(text, "\n") {
		at := lineStart // byte offset of the wrapped row
		lineEnd := lineStart + len(line)
		for _, r := range wrapRunes([]rune(line), width) {
			// A row holds the line's characters one for one, but draws
			// any space as an ASCII one, so its own bytes and columns
			// are not the text's. The last row has a space of its own.
			end := at
			for range r {
				if end < lineEnd {
					_, n := utf8.DecodeRuneInString(text[end:lineEnd])
					end += n
				}
			}
			// A word can go on in the next row, so stay on it until a
			// row holds its end.
			for next < len(ws) && ws[next].Start < end {
				from, to := max(ws[next].Start, at), min(ws[next].End, end)
				before := utf8.RuneCountInString(text[at:from])
				start := ansi.StringWidth(string(r[:before]))
				part := text[from:to]
				out = append(out, cellSpan{
					Row:   row,
					Start: start,
					End:   start + ansi.StringWidth(part),
					Text:  part,
					Word:  next,
				})
				if ws[next].End > end {
					break
				}
				next++
			}
			at = end
			row++
		}
		lineStart = lineEnd + 1
	}
	return out
}

// nameWords returns the words of people's names and handles as nameKeys,
// D'angelo both whole and in its parts.
func nameWords(users []mentionpicker.User) map[string]bool {
	names := map[string]bool{}
	notLetter := func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsMark(r) }
	notInName := func(r rune) bool { return notLetter(r) && r != '\'' }
	for _, u := range users {
		for _, s := range []string{u.DisplayName, u.Username} {
			s = strings.ToLower(strings.ReplaceAll(s, "’", "'"))
			for _, w := range strings.FieldsFunc(s, notInName) {
				names[strings.Trim(w, "'")] = true
				for _, part := range strings.FieldsFunc(w, notLetter) {
					names[part] = true
				}
			}
		}
	}
	return names
}

// nameKey is word as nameWords lists it: lowercase, with straight
// apostrophes and without 's.
func nameKey(word string) string {
	return strings.TrimSuffix(strings.ToLower(strings.ReplaceAll(word, "’", "'")), "'s")
}

// wrapRunes wraps a line as the textarea draws it. It is a copy of the
// unexported wrap in bubbles v2.1.0's textarea, which tells nobody where
// its rows start; TestWrapRunesMatchesTextarea fails if they part ways.
func wrapRunes(runes []rune, width int) [][]rune {
	var (
		lines  = [][]rune{{}}
		word   []rune
		row    int
		spaces int
	)
	pad := func(n int) []rune { return []rune(strings.Repeat(" ", n)) }

	for _, r := range runes {
		if unicode.IsSpace(r) {
			spaces++
		} else {
			word = append(word, r)
		}

		if spaces > 0 {
			if uniseg.StringWidth(string(lines[row]))+uniseg.StringWidth(string(word))+spaces > width {
				row++
				lines = append(lines, []rune{})
			}
			lines[row] = append(lines[row], word...)
			lines[row] = append(lines[row], pad(spaces)...)
			spaces = 0
			word = nil
		} else if uniseg.StringWidth(string(word))+runewidth.RuneWidth(word[len(word)-1]) > width {
			// A word as wide as the box is broken where it fills it.
			if len(lines[row]) > 0 {
				row++
				lines = append(lines, []rune{})
			}
			lines[row] = append(lines[row], word...)
			word = nil
		}
	}

	if uniseg.StringWidth(string(lines[row]))+uniseg.StringWidth(string(word))+spaces >= width {
		row++
		lines = append(lines, []rune{})
	}
	lines[row] = append(lines[row], word...)
	lines[row] = append(lines[row], pad(spaces+1)...)
	return lines
}
