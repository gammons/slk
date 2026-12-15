package image

import (
	"bytes"
	"strings"
	"testing"
)

// avatar placements used across the diff-touch tests: a 2-row avatar at
// the messages pane's first content column, and a second one further
// down, mirroring the real layout (avatars sit on blanked cells at
// cols 41-44 while the rest of the row carries the message text).
func avatarAt(key string, row int) SixelPlacement {
	return pl(key, row, 41, 2, 4)
}

// ECH sweeping from col 18 across the avatar's cells: the exact shape
// of the wipe observed on foot -- the renderer clearing a blank run on
// the author row from inside the sidebar, through the avatar columns.
func TestScanDiffTouches_ECHSweepAcrossAvatar(t *testing.T) {
	var s diffScanner
	top := avatarAt("a", 6)
	bottom := avatarAt("b", 29)
	touched := s.touchedPlacements([]byte("\x1b[6;18H\x1b[43X"), []SixelPlacement{top, bottom})
	if _, ok := touched[sixelSlot{row: 6, col: 41}]; !ok {
		t.Fatalf("ECH sweep across cols 41-44 did not touch the avatar: %v", touched)
	}
	if _, ok := touched[sixelSlot{row: 29, col: 41}]; ok {
		t.Fatal("row 29 was touched by a row-6 erase")
	}
}

// The renderer rewriting the line from the sidebar's first differing
// column writes the (unchanged) message text over the avatar cells.
func TestScanDiffTouches_ContentWriteThroughAvatar(t *testing.T) {
	var s diffScanner
	top := avatarAt("a", 6)
	diff := "\x1b[6;36H" + "│  ┃▌     Jira  11:06" + "\x1b[111X"
	touched := s.touchedPlacements([]byte(diff), []SixelPlacement{top})
	if _, ok := touched[sixelSlot{row: 6, col: 41}]; !ok {
		t.Fatalf("content write through cols 41-44 did not touch the avatar: %v", touched)
	}
}

// An EL from a column left of the avatar erases to the end of the
// line, avatar cells included.
func TestScanDiffTouches_EL0LeftOfAvatar(t *testing.T) {
	var s diffScanner
	top := avatarAt("a", 6)
	touched := s.touchedPlacements([]byte("\x1b[6;18H\x1b[K"), []SixelPlacement{top})
	if _, ok := touched[sixelSlot{row: 6, col: 41}]; !ok {
		t.Fatalf("EL0 from col 18 did not touch the avatar: %v", touched)
	}
}

// EL1 only clears up to and including the cursor; starting at col 40
// (the last column before the avatar) leaves it alone.
func TestScanDiffTouches_EL1RightOfAvatarSpares(t *testing.T) {
	var s diffScanner
	top := avatarAt("a", 6)
	touched := s.touchedPlacements([]byte("\x1b[6;40H\x1b[1K"), []SixelPlacement{top})
	if len(touched) != 0 {
		t.Fatalf("EL1 from col 40 touched the avatar: %v", touched)
	}
	// And one column further right it does reach the avatar.
	touched = s.touchedPlacements([]byte("\x1b[6;41H\x1b[1K"), []SixelPlacement{top})
	if len(touched) != 1 {
		t.Fatalf("EL1 from col 41 should touch the avatar: %v", touched)
	}
}

// Writes confined to columns right of the avatar's painted extent do
// not touch it.
func TestScanDiffTouches_WriteRightOfAvatarSpares(t *testing.T) {
	var s diffScanner
	top := avatarAt("a", 6)
	touched := s.touchedPlacements([]byte("\x1b[6;50H"+strings.Repeat("x", 20)), []SixelPlacement{top})
	if len(touched) != 0 {
		t.Fatalf("writes at cols 50+ touched the avatar: %v", touched)
	}
}

// ED0 from a row above erases everything below: avatars at and below
// the cursor die, ones above survive.
func TestScanDiffTouches_ED0Below(t *testing.T) {
	var s diffScanner
	high := avatarAt("hi", 14)
	low := avatarAt("lo", 29)
	touched := s.touchedPlacements([]byte("\x1b[27;5H\x1b[J"), []SixelPlacement{high, low})
	if _, ok := touched[sixelSlot{row: 29, col: 41}]; !ok {
		t.Fatalf("ED0 from row 27 did not touch the row-29 avatar: %v", touched)
	}
	if _, ok := touched[sixelSlot{row: 14, col: 41}]; ok {
		t.Fatal("ED0 from row 27 touched the row-14 avatar")
	}
}

// ED2 clears the screen: every placement is touched.
func TestScanDiffTouches_ED2TouchesEverything(t *testing.T) {
	var s diffScanner
	a := avatarAt("a", 6)
	b := avatarAt("b", 29)
	touched := s.touchedPlacements([]byte("\x1b[2J"), []SixelPlacement{a, b})
	if len(touched) != 2 {
		t.Fatalf("ED2 touched %d of 2 placements: %v", len(touched), touched)
	}
}

// Touching one row of a two-row placement touches the placement: the
// terminal splits the sixel and keeps the remainder, which reads as a
// broken image.
func TestScanDiffTouches_OneRowOfTwo(t *testing.T) {
	var s diffScanner
	top := avatarAt("a", 6)
	touched := s.touchedPlacements([]byte("\x1b[7;41H\x1b[2X"), []SixelPlacement{top})
	if _, ok := touched[sixelSlot{row: 6, col: 41}]; !ok {
		t.Fatalf("an erase on the avatar's second row did not touch it: %v", touched)
	}
}

// The cursor must advance by grapheme width: a wide emoji shifts the
// columns the terminal will use, and a following erase must be judged
// against the real positions. Text ending exactly at col 40 followed
// by a wide emoji occupying cols 40-41 leaves the erase starting at
// col 42 -- inside the avatar, so touched; with the same text one
// column earlier the erase starts at 41 and grazes col 41 only via the
// emoji's second half -- still touched. The discriminating case is the
// erase that starts at 42 with the avatar's first cell at 41 already
// covered by the emoji write.
func TestScanDiffTouches_WideCharColumnAccuracy(t *testing.T) {
	var s diffScanner
	top := avatarAt("a", 6)
	// cols 31-39: nine narrow cells; cols 40-41: the wide emoji; the
	// write therefore covers col 41 of the avatar.
	diff := "\x1b[6;31Habcdefghi🎤"
	touched := s.touchedPlacements([]byte(diff), []SixelPlacement{top})
	if _, ok := touched[sixelSlot{row: 6, col: 41}]; !ok {
		t.Fatalf("wide-char write reaching col 41 did not touch the avatar: %v", touched)
	}
}

// The cursor persists across scans: a diff that opens with a relative
// move continues from where the previous diff ended.
func TestScanDiffTouches_CursorPersistsAcrossScans(t *testing.T) {
	var s diffScanner
	top := avatarAt("a", 6)
	// First diff ends the cursor on row 6, col 40 (one CUP, ten cells
	// from col 30).
	s.touchedPlacements([]byte("\x1b[6;30H0123456789"), []SixelPlacement{top})
	// Second diff opens with a relative down+right into the avatar.
	touched := s.touchedPlacements([]byte("\x1b[2B\x1b[Cx"), []SixelPlacement{top})
	// Row 8, col 41: one row past the avatar (rows 6-7). Nothing hit.
	if len(touched) != 0 {
		t.Fatalf("cursor drift across scans produced a false touch: %v", touched)
	}
	// And a second relative move from that point lands back on the
	// avatar's rows via an absolute reposition anyway; pin the exact
	// absolute behaviour separately below.
	s2 := diffScanner{}
	touched2 := s2.touchedPlacements([]byte("\x1b[5;30H0123456789"), []SixelPlacement{top})
	if len(touched2) != 0 {
		t.Fatalf("untouched write produced touches: %v", touched2)
	}
	touched3 := s2.touchedPlacements([]byte("\x1b[2B\x1b[4X"), []SixelPlacement{top})
	// Cursor now row 7, col 40; ECH 4 covers cols 40-43 on row 7 --
	// the avatar's second row.
	if _, ok := touched3[sixelSlot{row: 6, col: 41}]; !ok {
		t.Fatalf("relative continuation did not reach the avatar: %v", touched3)
	}
}

// Boundary semantics: a write whose last cell ends right before the
// avatar's first column must not touch it. hit() treats its column
// range as [col0, col1), so one character at col 40 covers [40,41) and
// an avatar at col 41 stays clear; an ECH reaching col 41 does touch.
func TestScanDiffTouches_BoundaryColumn(t *testing.T) {
	var s diffScanner
	top := avatarAt("a", 6)
	if touched := s.touchedPlacements([]byte("\x1b[6;40Hx"), []SixelPlacement{top}); len(touched) != 0 {
		t.Fatalf("one char at col 40 touched the avatar at col 41: %v", touched)
	}
	if touched := s.touchedPlacements([]byte("\x1b[6;40H\x1b[1X"), []SixelPlacement{top}); len(touched) != 0 {
		t.Fatalf("ECH 1 at col 40 touched the avatar at col 41: %v", touched)
	}
	if touched := s.touchedPlacements([]byte("\x1b[6;40H\x1b[2X"), []SixelPlacement{top}); len(touched) != 1 {
		t.Fatalf("ECH 2 at col 40 (reaching col 41) did not touch the avatar: %v", touched)
	}
}

// A placement that is not in the frame's want list is not reported:
// its pixels are handled by the painter's erase, not a repaint.
func TestScanDiffTouches_OnlyRequestedPlacementsReported(t *testing.T) {
	var s diffScanner
	touched := s.touchedPlacements([]byte("\x1b[6;18H\x1b[43X"), nil)
	if len(touched) != 0 {
		t.Fatalf("nil placements produced touches: %v", touched)
	}
}

// markTouchedPlacements flags exactly the touched slots and leaves the
// rest of the slice alone.
func TestMarkTouchedPlacements(t *testing.T) {
	a := avatarAt("a", 6)
	b := avatarAt("b", 29)
	pls := []SixelPlacement{a, b}
	touched := map[sixelSlot]struct{}{{row: 29, col: 41}: {}}
	out := markTouchedPlacements(pls, touched)
	if out[0].Volatile {
		t.Fatal("untouched placement was marked volatile")
	}
	if !out[1].Volatile {
		t.Fatal("touched placement was not marked volatile")
	}
	if pls[1].Volatile {
		t.Fatal("the input slice was mutated")
	}
	if again := markTouchedPlacements(pls, nil); len(again) != len(pls) {
		t.Fatal("nil touched set changed the slice")
	}
}

// End-to-end through FrameOutput: a flush whose text sweeps the
// avatar's cells must carry a second paint of the same avatar, even
// though the frame text and the guard are unchanged. The control frame
// -- same placement, diff that stays clear of the avatar -- must not
// repaint.
func TestFrameOutput_RepaintsAvatarWhenDiffSweepsItsCells(t *testing.T) {
	var raw bytes.Buffer
	frames := NewSixelFrameStore()
	out := NewFrameOutput(&raw, frames)

	avatar := avatarAt("a", 6)
	body1 := "\x1b[1;1H" + strings.Repeat(" ", 40) + "header"
	id1 := frames.Publish(SixelFrame{Placements: []SixelPlacement{avatar}})
	if _, err := out.Write(markedFlush("t", id1, body1)); err != nil {
		t.Fatalf("frame 1 write: %v", err)
	}

	// Frame 2: identical placement (same slot, key, guard), text diff
	// that sweeps cols 18-60 on the avatar's first row.
	body2 := "\x1b[6;18H\x1b[43X"
	id2 := frames.Publish(SixelFrame{Placements: []SixelPlacement{avatar}})
	if _, err := out.Write(markedFlush("t", id2, body2)); err != nil {
		t.Fatalf("frame 2 write: %v", err)
	}

	got := raw.String()
	if n := strings.Count(got, "\x1bPqa\x1b\\"); n != 2 {
		t.Fatalf("avatar painted %d times after the cell sweep, want 2; output:\n%q", n, got)
	}
	// The repaint must follow the frame's text (after the sync close).
	paint2 := strings.LastIndex(got, "\x1bPqa\x1b\\")
	if sweep := strings.LastIndex(got, "\x1b[43X"); sweep > paint2 {
		t.Fatalf("repaint preceded the sweeping diff (sweep %d, paint %d)", sweep, paint2)
	}
}

// The control: a diff that never crosses the avatar's cells leaves the
// painter quiet -- no repaint, no churn.
func TestFrameOutput_NoRepaintWhenDiffStaysClear(t *testing.T) {
	var raw bytes.Buffer
	frames := NewSixelFrameStore()
	out := NewFrameOutput(&raw, frames)

	avatar := avatarAt("a", 6)
	id1 := frames.Publish(SixelFrame{Placements: []SixelPlacement{avatar}})
	if _, err := out.Write(markedFlush("t", id1, "\x1b[1;1Hheader")); err != nil {
		t.Fatalf("frame 1 write: %v", err)
	}
	id2 := frames.Publish(SixelFrame{Placements: []SixelPlacement{avatar}})
	if _, err := out.Write(markedFlush("t", id2, "\x1b[30;60Hclear-of-the-avatar")); err != nil {
		t.Fatalf("frame 2 write: %v", err)
	}
	if n := strings.Count(raw.String(), "\x1bPqa\x1b\\"); n != 1 {
		t.Fatalf("avatar painted %d times, want 1 (no-touch flush must stay quiet)", n)
	}
}

// The scan also catches the repaint need on the very flush that first
// paints an avatar whose rows the same diff already swept (the paint
// covers the erased cells in one flush).
func TestFrameOutput_FirstPaintAfterSweep(t *testing.T) {
	var raw bytes.Buffer
	frames := NewSixelFrameStore()
	out := NewFrameOutput(&raw, frames)

	avatar := avatarAt("a", 6)
	id := frames.Publish(SixelFrame{Placements: []SixelPlacement{avatar}})
	// The frame's own text sweeps the avatar's row before the paint
	// goes out; the paint must still be emitted (once).
	body := "\x1b[6;18H\x1b[43X"
	if _, err := out.Write(markedFlush("t", id, body)); err != nil {
		t.Fatalf("write: %v", err)
	}
	if n := strings.Count(raw.String(), "\x1bPqa\x1b\\"); n != 1 {
		t.Fatalf("avatar painted %d times, want 1", n)
	}
}
