package messages

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	// QuotePrefix marks the first line of a thread or draft preview.
	// QuoteIndent is the same display width, so a wrapped continuation
	// lines up under the text that follows the marker.
	QuotePrefix = "  > "
	QuoteIndent = "    "

	// QuotedPreviewLines is how many lines a Threads or Drafts preview
	// may occupy. A longer message keeps the first lines and ends the
	// last one with an ellipsis, so one card cannot fill the pane.
	QuotedPreviewLines = 4
)

// WrapQuoted wraps text to width columns, the first line starting with
// QuotePrefix and each continuation with QuoteIndent. Wrapping breaks on
// word boundaries and measures display width (wide characters and emoji
// included) via WordWrap. At most maxLines lines are returned; when text
// needs more, the last line ends with an ellipsis. Newlines in text are
// folded to spaces before wrapping, matching the single-line preview
// these lists used to draw. ANSI in text is preserved.
func WrapQuoted(text string, width, maxLines int) []string {
	if maxLines < 1 {
		maxLines = 1
	}
	if width < 1 {
		return []string{""}
	}
	prefixWidth := lipgloss.Width(QuotePrefix)
	textWidth := width - prefixWidth
	if textWidth < 1 {
		line := QuotePrefix
		if lipgloss.Width(line) > width {
			line = ansi.Truncate(line, width, "")
		}
		return []string{line}
	}

	flat := strings.ReplaceAll(text, "\n", " ")
	parts := strings.Split(WordWrap(flat, textWidth), "\n")
	if len(parts) == 0 {
		parts = []string{""}
	}
	if len(parts) > maxLines {
		parts = parts[:maxLines]
		parts[len(parts)-1] = ellipsize(parts[len(parts)-1], textWidth)
	}

	out := make([]string, len(parts))
	for i, part := range parts {
		lead := QuoteIndent
		if i == 0 {
			lead = QuotePrefix
		}
		line := lead + part
		if lipgloss.Width(line) > width {
			line = ansi.Truncate(line, width, "…")
		}
		out[i] = line
	}
	return out
}

// ellipsize reports s ending in "…", within width display columns, so a
// capped preview shows that more text was cut.
func ellipsize(s string, width int) string {
	if width <= 0 {
		return ""
	}
	marked := s + "…"
	if lipgloss.Width(marked) <= width {
		return marked
	}
	return ansi.Truncate(marked, width, "…")
}
