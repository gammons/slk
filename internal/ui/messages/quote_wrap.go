package messages

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	// PreviewPad is the indent of every wrapped preview line. The first
	// line and each continuation use it, so the text shares one left
	// edge. There is no ">" marker.
	PreviewPad = "  "

	// QuotedPreviewLines is how many lines a Threads or Drafts preview
	// may occupy. A longer message keeps the first lines and ends the
	// last one with an ellipsis, so one card cannot fill the pane.
	QuotedPreviewLines = 4
)

// WrapQuoted wraps text to width columns. Every line, including the
// first, starts with PreviewPad, so a continuation lines up with the
// first line of text. Wrapping breaks on word boundaries and measures
// display width (wide characters and emoji included) via WordWrap. At
// most maxLines lines are returned; when text needs more, the last line
// ends with an ellipsis. Newlines in text are folded to spaces before
// wrapping. ANSI in text is preserved, and a style that continues onto
// the next line is repeated there: each preview line is drawn on its
// own, and a reset at the end of one line would otherwise drop the style.
// The open style is put back with carryPen.
func WrapQuoted(text string, width, maxLines int) []string {
	if maxLines < 1 {
		maxLines = 1
	}
	if width < 1 {
		return []string{""}
	}
	padWidth := lipgloss.Width(PreviewPad)
	textWidth := width - padWidth
	if textWidth < 1 {
		line := PreviewPad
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
	// carryPen is the one place a style or link that is still open at a
	// line break is closed and put back on the next line.
	parts = strings.Split(carryPen(strings.Join(parts, "\n")), "\n")

	out := make([]string, len(parts))
	for i, part := range parts {
		line := PreviewPad + part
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
