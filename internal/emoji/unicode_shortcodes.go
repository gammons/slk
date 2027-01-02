package emoji

import (
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

var (
	unicodeToShortcodeOnce    sync.Once
	unicodeToShortcodeByFirst map[rune][]string
	unicodeToShortcodeMap     map[string]string
)

func initUnicodeToShortcode() (map[rune][]string, map[string]string) {
	unicodeToShortcodeOnce.Do(func() {
		// Build a reverse map: glyph -> canonical shortcode name.
		byGlyph := make(map[string]string, len(slackCodeMap))
		for k, glyph := range slackCodeMap {
			name := strings.Trim(k, ":")
			if name == "" || glyph == "" {
				continue
			}
			set := func(key string) {
				if key == "" {
					return
				}
				if prev, ok := byGlyph[key]; ok {
					// Prefer canonical name.
					if CanonicalSlackName(name, nil) == name && CanonicalSlackName(prev, nil) != prev {
						byGlyph[key] = name
					}
					return
				}
				byGlyph[key] = name
			}
			set(glyph)
			// Also map the FE0F-less form for emoji-presentation glyphs
			// (e.g. ❤ -> heart, when the codemap stores ❤️).
			if noVS := strings.ReplaceAll(glyph, "\ufe0f", ""); noVS != glyph {
				set(noVS)
			}
			// And the FE0F form for text-presentation glyphs stored bare.
			if !strings.ContainsRune(glyph, 0xfe0f) && !strings.Contains(glyph, "\u200d") {
				runes := []rune(glyph)
				if len(runes) == 1 {
					set(string(runes[0]) + "\ufe0f")
				}
			}
		}
		byFirst := make(map[rune][]string)
		for k := range byGlyph {
			r, _ := utf8.DecodeRuneInString(k)
			if r == utf8.RuneError {
				continue
			}
			byFirst[r] = append(byFirst[r], k)
		}
		for r := range byFirst {
			keys := byFirst[r]
			sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
			byFirst[r] = keys
		}
		unicodeToShortcodeByFirst = byFirst
		unicodeToShortcodeMap = byGlyph
	})
	return unicodeToShortcodeByFirst, unicodeToShortcodeMap
}

// UnicodeToShortcodes replaces known Unicode emoji glyphs in s with
// their :shortcode: form. It is the inverse of ExpandShortcodes for
// display normalization: Matrix messages carry Unicode emoji, while
// slk's TUI emoji pipeline renders :shortcode: tokens consistently.
//
// It does not replace a glyph that is part of a larger joined emoji
// sequence (ZWJ/skin-tone/VS16 chain) unless the whole matched form is
// the sequence boundary-safe match.
func UnicodeToShortcodes(s string) string {
	byFirst, byGlyph := initUnicodeToShortcode()
	if len(byFirst) == 0 || s == "" {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		// Don't replace inside a joined sequence.
		if i > 0 {
			prev, _ := utf8.DecodeLastRuneInString(s[:i])
			if prev == '\u200d' {
				r, size := utf8.DecodeRuneInString(s[i:])
				b.WriteRune(r)
				i += size
				continue
			}
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		candidates := byFirst[r]
		if len(candidates) == 0 {
			b.WriteRune(r)
			i += size
			continue
		}
		matched := ""
		name := ""
		for _, k := range candidates {
			if strings.HasPrefix(s[i:], k) {
				// Reject partial match that would split a joined/toned sequence.
				nextIdx := i + len(k)
				if nextIdx < len(s) {
					next, _ := utf8.DecodeRuneInString(s[nextIdx:])
					if next == '\u200d' || (next >= 0x1F3FB && next <= 0x1F3FF) {
						continue
					}
					// Don't consume a bare base when a VS16-joined form continues
					// except we already prefer mapped forms via keys; a trailing
					// FE0F after a non-FE0F match may indicate a different sequence.
					if next == 0xFE0F && !strings.HasSuffix(k, "\ufe0f") {
						// only allow if the FE0F form was not a better key
						if _, ok := byGlyph[k+"\ufe0f"]; ok {
							continue
						}
					}
				}
				matched = k
				name = byGlyph[k]
				break
			}
		}
		if matched != "" {
			b.WriteString(":")
			b.WriteString(name)
			b.WriteString(":")
			i += len(matched)
			continue
		}
		// No full match. If this rune starts a toned sequence we don't have a
		// shortcode for, keep the base and its modifier together so the
		// modifier isn't normalized into a stray :skin-tone-*: token.
		if i+size < len(s) {
			next, nextSize := utf8.DecodeRuneInString(s[i+size:])
			if next >= 0x1F3FB && next <= 0x1F3FF {
				b.WriteRune(r)
				b.WriteRune(next)
				i += size + nextSize
				continue
			}
		}
		b.WriteRune(r)
		i += size
	}
	return b.String()
}
