package image

import (
	"github.com/charmbracelet/x/ansi"
)

// This file makes the sixel painter respond to what the terminal is
// actually told to do, rather than to what the frame model believes is
// on screen.
//
// A sixel image lives on cells the frame text leaves blank (avatar
// slots) or covers outright (inline images). The terminal drops sixel
// pixels from every cell it prints or erases, so ANY renderer write
// that crosses an image's cells kills part of it -- including writes
// whose visible text is identical to the previous frame's: ultraviolet
// repaints lines at cell level for reasons the cell-level diff sees
// and a string-level hash does not (a first-diff column sweep starting
// in the sidebar, the leading-blank EL optimization, an erase whose
// style the string does not distinguish). The frame guard hashes the
// frame string, so such rewrites look like no-ops to the painter and
// the pixels are simply gone.
//
// The scanner below walks the exact byte diff the renderer is about to
// write -- the one authority on what the terminal will do -- and
// reports every placement whose painted extent those bytes touch.
// FrameOutput folds that set into the plan as forced repaints, so the
// pixels are restored in the same flush that destroyed them. The scan
// is a small VT interpreter: absolute and relative cursor motion, EL,
// ED, ECH, ICH/DCH, SGR and OSC/DCS pass-through, and printable text
// advanced by grapheme width (the same decoder the renderer's cells
// use, so wide characters land on the columns the terminal will use).

// diffScanner tracks the terminal cursor through renderer diffs. One
// instance lives on the FrameOutput and persists across flushes: a
// diff that begins with a relative move continues from where the
// previous diff left the cursor. The painter's own inserted bytes
// (DECSC/CUP/.../DECRC around erases and paints) are not part of the
// scanned diff and are cursor-neutral, so they need no accounting.
//
// Not safe for concurrent use; call from the serialized output path
// only, like the painter.
type diffScanner struct {
	row, col           int
	savedRow, savedCol int
}

func (s *diffScanner) save() {
	s.savedRow, s.savedCol = s.row, s.col
}

func (s *diffScanner) restore() {
	s.row, s.col = s.savedRow, s.savedCol
}

// touchedPlacements walks diff and returns the slots of pls whose
// painted extents the diff writes into or erases. pls may be nil (a
// write with no frame): the cursor is still tracked, nothing is
// collected. The returned map keys on the placement's slot, matching
// SixelPainter's slot identity.
func (s *diffScanner) touchedPlacements(diff []byte, pls []SixelPlacement) map[sixelSlot]struct{} {
	type rect struct {
		row0, row1 int // inclusive rows
		col0, col1 int // inclusive cols
	}
	rects := make([]rect, len(pls))
	for i, pl := range pls {
		r, c := paintedExtent(pl)
		rects[i] = rect{pl.Row, pl.Row + r - 1, pl.Col, pl.Col + c - 1}
	}

	var touched map[sixelSlot]struct{}
	add := func(i int) {
		if touched == nil {
			touched = make(map[sixelSlot]struct{})
		}
		touched[sixelSlot{row: pls[i].Row, col: pls[i].Col}] = struct{}{}
	}
	// hit marks placements on row whose columns meet [col0, col1)
	// (col0 inclusive, col1 exclusive; col1 may exceed the line for
	// to-end erases).
	hit := func(row, col0, col1 int) {
		for i := range rects {
			if row < rects[i].row0 || row > rects[i].row1 {
				continue
			}
			if col1 <= rects[i].col0 || col0 > rects[i].col1 {
				continue
			}
			add(i)
		}
	}
	// hitRows marks every placement with a row in [row0, row1].
	hitRows := func(row0, row1 int) {
		for i := range rects {
			if rects[i].row1 < row0 || rects[i].row0 > row1 {
				continue
			}
			add(i)
		}
	}

	i, n := 0, len(diff)
	for i < n {
		b := diff[i]
		if b != 0x1b {
			switch b {
			case 0x0d:
				s.col = 1
			case 0x0a:
				s.row++
			case 0x08:
				if s.col > 1 {
					s.col--
				}
			case 0x09:
				s.col = (s.col-1)/8*8 + 9
			default:
				if b < 0x20 || b == 0x7f {
					i++
					continue
				}
				cluster, w := ansi.FirstGraphemeCluster(diff[i:], ansi.GraphemeWidth)
				hit(s.row, s.col, s.col+w)
				s.col += w
				i += len(cluster)
				continue
			}
			i++
			continue
		}
		if i+1 >= n {
			break
		}
		switch diff[i+1] {
		case '[':
			j := i + 2
			if j < n && diff[j] >= 0x3c && diff[j] <= 0x3f {
				j++
			}
			start := j
			for j < n && (diff[j] >= 0x30 && diff[j] <= 0x3f || diff[j] >= 0x20 && diff[j] <= 0x2f) {
				j++
			}
			if j >= n {
				return touched
			}
			final := diff[j]
			params := diff[start:j]
			switch final {
			case 'm', 'h', 'l', 'n', 't', 'c', 'o', 'q':
				// No cells, no tracked cursor motion.
			case 'H', 'f':
				s.row, s.col = csiParam(params, 0, 1), csiParam(params, 1, 1)
			case 'd':
				s.row = csiParam(params, 0, 1)
			case 'G', '`':
				s.col = csiParam(params, 0, 1)
			case 'A':
				s.row -= csiParam(params, 0, 1)
			case 'B':
				s.row += csiParam(params, 0, 1)
			case 'C':
				s.col += csiParam(params, 0, 1)
			case 'D':
				s.col -= csiParam(params, 0, 1)
			case 'E':
				s.row += csiParam(params, 0, 1)
				s.col = 1
			case 'F':
				s.row -= csiParam(params, 0, 1)
				s.col = 1
			case 'K':
				switch csiParam(params, 0, 0) {
				case 0:
					hit(s.row, s.col, 1<<30)
				case 1:
					hit(s.row, 1, s.col+1)
				default:
					hit(s.row, 1, 1<<30)
				}
			case 'J':
				switch csiParam(params, 0, 0) {
				case 0:
					hit(s.row, s.col, 1<<30)
					hitRows(s.row+1, 1<<30)
				case 1:
					hitRows(1, s.row-1)
					hit(s.row, 1, s.col+1)
				default:
					hitRows(1, 1<<30)
				}
			case 'X':
				k := csiParam(params, 0, 1)
				hit(s.row, s.col, s.col+k)
			case '@', 'P':
				// ICH/DCH shift the row's cells horizontally; every
				// cell from the cursor to the line end takes new
				// content. Anything painted on those cells is
				// overwritten or partly erased.
				hit(s.row, s.col, 1<<30)
			case 's':
				s.save()
			case 'u':
				s.restore()
			}
			if s.row < 1 {
				s.row = 1
			}
			if s.col < 1 {
				s.col = 1
			}
			i = j + 1
			continue
		case ']', 'P', '_', '^', 'X':
			// OSC / DCS / APC / PM / SOS: skip to BEL or ST.
			end := -1
			for k := i + 2; k < n; k++ {
				if diff[k] == 0x07 {
					end = k + 1
					break
				}
				if diff[k] == 0x1b && k+1 < n && diff[k+1] == '\\' {
					end = k + 2
					break
				}
			}
			if end < 0 {
				return touched
			}
			i = end
			continue
		case '7':
			s.save()
			i += 2
			continue
		case '8':
			s.restore()
			i += 2
			continue
		case 'D':
			s.row++
			i += 2
			continue
		case 'E':
			s.row++
			s.col = 1
			i += 2
			continue
		case 'M':
			if s.row > 1 {
				s.row--
			}
			i += 2
			continue
		default:
			i += 2
			continue
		}
	}
	return touched
}

// markTouchedPlacements returns pls with Volatile set on every
// placement whose slot is in touched, copying the slice only when
// something actually changed. Volatile is exactly the repaint
// semantics the touched set needs: paint this frame, skip the
// redundant erase (the diff already blanked the cells).
func markTouchedPlacements(pls []SixelPlacement, touched map[sixelSlot]struct{}) []SixelPlacement {
	if len(touched) == 0 || len(pls) == 0 {
		return pls
	}
	var out []SixelPlacement
	for i := range pls {
		if _, ok := touched[sixelSlot{row: pls[i].Row, col: pls[i].Col}]; !ok {
			continue
		}
		if out == nil {
			out = make([]SixelPlacement, len(pls))
			copy(out, pls)
		}
		out[i].Volatile = true
	}
	if out == nil {
		return pls
	}
	return out
}

// csiParam reads the k-th (0-based) parameter of a CSI sequence, or
// dflt when the parameter is absent, empty or zero (the ANSI default).
func csiParam(params []byte, k, dflt int) int {
	parts := splitParams(string(params))
	if k < len(parts) {
		if v, ok := atoi(parts[k]); ok {
			return v
		}
	}
	return dflt
}

func splitParams(params string) []string {
	var parts []string
	start := 0
	for i := 0; i <= len(params); i++ {
		if i == len(params) || params[i] == ';' {
			parts = append(parts, params[start:i])
			start = i + 1
		}
	}
	return parts
}
