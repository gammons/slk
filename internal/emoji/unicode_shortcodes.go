package emoji

import (
	"sort"
	"strings"
	"sync"
)

var (
	unicodeToShortcodeReplacerOnce sync.Once
	unicodeToShortcodeReplacer     *strings.Replacer
)

func initUnicodeToShortcodeReplacer() *strings.Replacer {
	unicodeToShortcodeReplacerOnce.Do(func() {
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
			if strings.IndexRune(glyph, 0xfe0f) < 0 && !strings.Contains(glyph, "\u200d") {
				runes := []rune(glyph)
				if len(runes) == 1 {
					set(string(runes[0]) + "\ufe0f")
				}
			}
		}
		keys := make([]string, 0, len(byGlyph))
		for k := range byGlyph {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
		pairs := make([]string, 0, len(keys)*2)
		for _, k := range keys {
			pairs = append(pairs, k, ":"+byGlyph[k]+":")
		}
		unicodeToShortcodeReplacer = strings.NewReplacer(pairs...)
	})
	return unicodeToShortcodeReplacer
}

// UnicodeToShortcodes replaces known Unicode emoji glyphs in s with
// their :shortcode: form. It is the inverse of ExpandShortcodes for
// display normalization: Matrix messages carry Unicode emoji, while
// slk's TUI emoji pipeline renders :shortcode: tokens consistently.
func UnicodeToShortcodes(s string) string {
	return initUnicodeToShortcodeReplacer().Replace(s)
}
