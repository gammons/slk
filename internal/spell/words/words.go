// Package words picks the words of a chat message that are worth spell
// checking. It is pure, so the composer can use it without importing the
// checker.
package words

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Word is a word worth checking; Start and End are byte offsets in the
// text it came from.
type Word struct {
	Text       string
	Start, End int
}

var (
	// Whole-text spans that hold no prose, blanked in this order.
	skipped = []*regexp.Regexp{
		regexp.MustCompile("(?s)```.*?(?:```|$)"),
		regexp.MustCompile("`[^`\n]+`"),
		regexp.MustCompile(`^/\S+`),
		regexp.MustCompile(`\]\([^)\s]*\)`),
	}
	chunk     = regexp.MustCompile(`\S+`)
	emojiCode = regexp.MustCompile(`:[\w+'-]+:`)
	innerDot  = regexp.MustCompile(`[\p{L}\p{N}]\.[\p{L}\p{N}]`)
	word      = regexp.MustCompile(`[\p{L}\p{M}\p{N}_]+(?:['’-][\p{L}\p{M}\p{N}_]+)*`)
)

// Split returns the words of text to check, in order. It leaves out
// code, links, addresses, paths, mentions, channels, emoji codes, a
// leading slash command, and words that are names of things rather than
// prose (API, fooBar, v2).
func Split(text string) []Word {
	masked := []byte(text)
	for _, re := range skipped {
		blank(masked, re.FindAllIndex(masked, -1))
	}
	for _, at := range chunk.FindAllIndex(masked, -1) {
		if notProse(string(masked[at[0]:at[1]])) {
			blank(masked, [][]int{at})
		}
	}
	blank(masked, emojiCode.FindAllIndex(masked, -1))

	var out []Word
	for _, at := range word.FindAllIndex(masked, -1) {
		start, end := at[0], at[1]
		// _italic_ is markup around a word, not part of it.
		for start < end && masked[start] == '_' {
			start++
		}
		for end > start && masked[end-1] == '_' {
			end--
		}
		if w := text[start:end]; checkable(w) {
			out = append(out, Word{Text: w, Start: start, End: end})
		}
	}
	return out
}

// blank overwrites the given byte ranges with spaces, so the offsets of
// everything else stay put.
func blank(b []byte, ranges [][]int) {
	for _, at := range ranges {
		for i := at[0]; i < at[1]; i++ {
			b[i] = ' '
		}
	}
}

// notProse reports whether a whitespace-delimited chunk is a link, an
// address, a path, a mention or a channel.
func notProse(s string) bool {
	s = strings.TrimLeft(s, `([{<"'*_~`+"“‘")
	switch {
	case strings.Contains(s, "://"), strings.Contains(s, "@"),
		strings.HasPrefix(s, "#"), strings.HasPrefix(s, "www."),
		strings.HasPrefix(s, "/"), strings.HasPrefix(s, "./"):
		return true
	}
	return strings.Count(s, "/") >= 2 || innerDot.MatchString(s)
}

// checkable reports whether a dictionary has anything to say about w.
func checkable(w string) bool {
	letters := 0
	partStart := true // at the first letter of the word or of a hyphenated part
	for _, r := range w {
		switch {
		case r == '_' || unicode.IsNumber(r):
			return false
		case unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana,
			unicode.Thai, unicode.Lao, unicode.Khmer, unicode.Myanmar):
			return false
		case r == '-':
			partStart = true
		case unicode.IsLetter(r):
			if unicode.IsUpper(r) && !partStart {
				return false
			}
			letters++
			partStart = false
		}
	}
	return letters >= 2 && utf8.ValidString(w)
}
