package messages

import (
	"strings"
	"testing"

	bubblesansi "github.com/gammons/slk/internal/bubbles/ansi"
)

// A very long (or newline-heavy) header topic must not push the message
// area off screen; at most maxHeaderTopicLines lines remain and the last
// visible line is truncated with an ellipsis.
func TestCapHeaderTopicLimitsLines(t *testing.T) {
	long := strings.Repeat("long topic words ", 40)
	got := capHeaderTopic(long, 40, 0)
	lines := strings.Split(got, "\n")
	if len(lines) != maxHeaderTopicLines {
		t.Fatalf("got %d lines, want %d:\n%s", len(lines), maxHeaderTopicLines, got)
	}
	if !strings.HasSuffix(lines[len(lines)-1], "…") {
		t.Errorf("last topic line lacks ellipsis: %q", lines[len(lines)-1])
	}
	for i, line := range lines {
		if w := bubblesansi.Cells(line); w > 40 {
			t.Errorf("line %d width %d exceeds 40: %q", i, w, line)
		}
	}

	// Short topics are kept whole.
	if got := capHeaderTopic("Ship it", 40, 0); got != "Ship it" {
		t.Errorf("short topic = %q, want unchanged", got)
	}
}

// Truncation must never leave half an image slot behind: fillImageSlots
// would fail to replace it and draw a placeholder rune.
func TestCapHeaderTopicKeepsImageSlotsWhole(t *testing.T) {
	slot := imageSlot(2)
	line := strings.Repeat("a"+slot, 20)
	got := capHeaderTopic(line, 15, 2)
	stripped := strings.ReplaceAll(got, slot, "")
	if strings.ContainsRune(stripped, '\U0010EEED') {
		t.Fatalf("truncated topic split an image slot: %q", got)
	}
	for i, l := range strings.Split(got, "\n") {
		if w := bubblesansi.Cells(l); w > 15 {
			t.Errorf("line %d width %d exceeds 15: %q", i, w, l)
		}
	}
}

// A long room topic leaves the messages pane room to draw messages.
func TestLongTopicLeavesMessagesVisible(t *testing.T) {
	msgs := []MessageItem{{
		TS:        "1.0",
		UserName:  "alice",
		Text:      "VISIBLE_MESSAGE_BODY",
		Timestamp: "10:00 AM",
	}}
	m := New(msgs, "general")
	m.SetChannel("general", strings.Repeat("very long topic line ", 80))
	out := m.View(8, 60)
	if !strings.Contains(out, "VISIBLE_MESSAGE_BODY") {
		t.Fatalf("long topic hid the message:\n%s", out)
	}
	if m.ChromeHeight() > 1+maxHeaderTopicLines {
		t.Errorf("ChromeHeight = %d, want at most %d", m.ChromeHeight(), 1+maxHeaderTopicLines)
	}
}
