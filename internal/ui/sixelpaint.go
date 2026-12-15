package ui

import (
	"encoding/binary"
	"hash/fnv"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"
	imgpkg "github.com/gammons/slk/internal/image"
	"github.com/gammons/slk/internal/ui/wintree"
)

// This file contains the pure View-time sixel placement pipeline: it
// collects which images the current frame wants, converts pane-local
// coordinates into absolute 1-based terminal coordinates, and computes
// the frame guards that detect rewrites underneath an image.
//
// It owns no painter and no writer. Publication happens in
// finalizeSixelView, and the actual terminal writes happen later in
// internal/image's FrameOutput, after the exact Bubble Tea frame's text
// diff has been flushed.

// absoluteWindowSixelPlacements converts one window leaf's pane-local
// placements into absolute 1-based terminal coordinates. rect is the
// leaf's rectangle relative to the messages region; messagesRegionX is
// the absolute column where the messages region begins (the sidebar's
// end).
//
// Leaf-relative mapping (mirrors renderUnfocusedWindow / borderedPane):
//
//	baseX       = messagesRegionX + rect.X
//	contentLeft = baseX + 1                         // left border
//	contentTop  = rect.Y + 1 + chromeHeight         // top border + model chrome
//	right       = baseX + rect.W - 1                // right border starts here
//	bottom      = rect.Y + rect.H - 1               // bottom border starts here
//
// A placement is rejected when its footprint reaches past the leaf's
// right or bottom exclusive boundary — each window clips to its own
// border, not to a global pane edge or status bar. Guards are NOT
// attached here: finalizeSixelView hashes the complete screen string
// and stamps every placement after the frame exists.
func absoluteWindowSixelPlacements(
	paints []imgpkg.SixelPaint,
	chromeHeight int,
	rect wintree.Rect,
	messagesRegionX int,
) []imgpkg.SixelPlacement {
	baseX := messagesRegionX + rect.X
	contentLeft := baseX + 1
	contentTop := rect.Y + 1 + chromeHeight
	right := baseX + rect.W - 1
	bottom := rect.Y + rect.H - 1

	out := make([]imgpkg.SixelPlacement, 0, len(paints))
	for _, paint := range paints {
		if paint.Rows <= 0 || paint.Cols <= 0 {
			continue
		}
		col := contentLeft + paint.Col
		row := contentTop + paint.Row
		if col+paint.Cols > right || row+paint.Rows > bottom {
			continue
		}
		margin := paint.MarginSGR
		if col+paint.Cols >= right || row+paint.Rows >= bottom {
			// The margin cell would land on the pane border.
			margin = ""
		}
		out = append(out, imgpkg.SixelPlacement{
			Key:       paint.Key,
			Row:       row + 1, // CUP is 1-based
			Col:       col + 1,
			Rows:      paint.Rows,
			Cols:      paint.Cols,
			Bytes:     paint.Bytes,
			MarginSGR: margin,
		})
	}
	return out
}

// absolutePreviewSixelPlacement converts the preview overlay's
// panel-local placement into absolute 1-based terminal coordinates.
//
// Unlike the messages pane, the preview panel has no border of its own
// (see renderPreviewPanel: exactSize wraps the raw overlay content
// directly) and always starts at the top of the content area — its left
// edge is the same column the messages pane's left border sits at
// (a.layout.SidebarEnd()), just without the "+1 for the border" the
// messages pane needs. Preview.View() already fits the image inside its
// own bounds via fitInto, so unlike the messages pane there is no
// partial-visibility/scrolling case to clip against here.
func (a *App) absolutePreviewSixelPlacement(p imgpkg.SixelPaint) (imgpkg.SixelPlacement, bool) {
	if p.Rows <= 0 || p.Cols <= 0 {
		return imgpkg.SixelPlacement{}, false
	}
	left := a.layout.SidebarEnd() + p.Col
	top := p.Row

	return imgpkg.SixelPlacement{
		Key:       p.Key,
		Row:       top + 1, // CUP is 1-based
		Col:       left + 1,
		Rows:      p.Rows,
		Cols:      p.Cols,
		Bytes:     p.Bytes,
		MarginSGR: p.MarginSGR,
	}, true
}

// stampFrameGuards sets each placement's Guard to a fingerprint of the
// frame rows under it, starting at its 0-based screen row Row-1.
//
// A change there means bubbletea rewrote those lines and painted over
// the image, so the painter must repaint even though the placement is
// otherwise identical. The screen is split once and every row hashed
// at most once, however many placements share it: a frame can carry
// hundreds of emoji, and splitting the whole screen per placement made
// this O(placements x screen).
//
// It also sets Volatile on a placement whose rows the renderer rewrites
// on every flush. Ultraviolet's transformLine repaints any line holding
// a cell wider than one column — an emoji, CJK — with an EraseLineRight
// from column 0 even when the line is unchanged between frames, and the
// erase removes the sixel pixels sitting on that line. The guard
// fingerprints only the frame text, which is unchanged, so without this
// the painter would never repaint the image. The renderer measures
// cells with grapheme widths (declareGraphemeWidths), so the test here
// mirrors that: any grapheme cluster wider than one column makes the
// row drift.
func stampFrameGuards(screen string, placements []imgpkg.SixelPlacement) {
	if screen == "" || len(placements) == 0 {
		return
	}
	lines := strings.Split(screen, "\n")
	rowHash := make(map[int]uint64, len(placements))
	hashRow := func(r int) uint64 {
		if h, ok := rowHash[r]; ok {
			return h
		}
		f := fnv.New64a()
		f.Write([]byte(lines[r]))
		h := f.Sum64()
		rowHash[r] = h
		return h
	}
	rowDrift := make(map[int]bool, len(placements))
	driftRow := func(r int) bool {
		if d, ok := rowDrift[r]; ok {
			return d
		}
		d := r >= 0 && r < len(lines) && lineHasWideCell(lines[r])
		rowDrift[r] = d
		return d
	}
	for i := range placements {
		top, rows := placements[i].Row-1, placements[i].Rows
		f := fnv.New64a()
		var b [8]byte
		for r := top; r < top+rows && r < len(lines); r++ {
			if r < 0 {
				continue
			}
			if driftRow(r) {
				placements[i].Volatile = true
			}
			binary.LittleEndian.PutUint64(b[:], hashRow(r))
			f.Write(b[:])
			f.Write([]byte{0})
		}
		placements[i].Guard = strconv.FormatUint(f.Sum64(), 36)
	}
}

// lineHasWideCell reports whether the screen line holds a cell the
// renderer records as wider than one column. It walks the line with the
// same decoder the renderer decomposes cells with, so escape sequences
// carry no cells and every printable cluster's width is the one the
// renderer's drift test sees.
func lineHasWideCell(line string) bool {
	var state byte
	for len(line) > 0 {
		_, w, n, newState := ansi.GraphemeWidth.DecodeSequenceInString(line, state, nil)
		if n <= 0 {
			return false
		}
		if w > 1 {
			return true
		}
		line, state = line[n:], newState
	}
	return false
}
