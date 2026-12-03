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
	parts = strings.Split(reopenSGRLines(strings.Join(parts, "\n")), "\n")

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

// reopenSGRLines repeats the graphic rendition that is still open at a
// line break onto the start of the next line. WordWrap splits on spaces,
// so a bold or colored run that covers several words keeps its opener on
// the first word and its closer on the last. A later line would otherwise
// draw in the terminal default once the previous line's reset lands.
func reopenSGRLines(s string) string {
	if !strings.Contains(s, "\n") || !strings.Contains(s, "\x1b") {
		return s
	}
	lines := strings.Split(s, "\n")
	var active []string
	changed := false
	for i, line := range lines {
		if i > 0 && len(active) > 0 {
			var b strings.Builder
			for _, seq := range active {
				b.WriteString(seq)
			}
			b.WriteString(line)
			lines[i] = b.String()
			changed = true
		}
		active = sgrStateAfter(line, active)
	}
	if !changed {
		return s
	}
	return strings.Join(lines, "\n")
}

// sgrStateAfter returns the SGR sequences still in effect after line,
// starting from active. A reset clears them. The returned slice does not
// alias active.
func sgrStateAfter(line string, active []string) []string {
	if !strings.Contains(line, "\x1b") {
		return active
	}
	b := append([]string(nil), active...)
	for i := 0; i < len(line); i++ {
		if line[i] != 0x1b || i+1 >= len(line) {
			continue
		}
		switch line[i+1] {
		case '[':
			j := i + 2
			for j < len(line) && line[j] < 0x40 {
				j++
			}
			if j >= len(line) {
				return b
			}
			if line[j] == 'm' {
				body := line[i+2 : j]
				if body == "" || body == "0" || strings.HasPrefix(body, "0;") {
					b = b[:0]
				} else {
					b = append(b, line[i:j+1])
				}
			}
			i = j
		case ']':
			j := i + 2
			for j < len(line) {
				if line[j] == 0x07 {
					i = j
					break
				}
				if line[j] == 0x1b && j+1 < len(line) && line[j+1] == '\\' {
					i = j + 1
					break
				}
				j++
			}
			if j >= len(line) {
				return b
			}
		}
	}
	return b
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
