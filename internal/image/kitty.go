package image

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	imgpng "image/png"
	"io"
	"os"
	"strings"
	"sync"
	"unsafe"

	"github.com/gammons/slk/internal/debuglog"
	"github.com/gammons/slk/internal/memcache"
	"golang.org/x/image/draw"
)

// kittyDiacritics is the 297-entry table from kitty's rowcolumn-diacritics.txt.
// Index i -> rune used to encode row-or-column index i in unicode-placeholder mode.
var kittyDiacritics = []rune{
	0x0305, 0x030D, 0x030E, 0x0310, 0x0312, 0x033D, 0x033E, 0x033F, 0x0346, 0x034A,
	0x034B, 0x034C, 0x0350, 0x0351, 0x0352, 0x0357, 0x035B, 0x0363, 0x0364, 0x0365,
	0x0366, 0x0367, 0x0368, 0x0369, 0x036A, 0x036B, 0x036C, 0x036D, 0x036E, 0x036F,
	0x0483, 0x0484, 0x0485, 0x0486, 0x0487, 0x0592, 0x0593, 0x0594, 0x0595, 0x0597,
	0x0598, 0x0599, 0x059C, 0x059D, 0x059E, 0x059F, 0x05A0, 0x05A1, 0x05A8, 0x05A9,
	0x05AB, 0x05AC, 0x05AF, 0x05C4, 0x0610, 0x0611, 0x0612, 0x0613, 0x0614, 0x0615,
	0x0616, 0x0617, 0x0657, 0x0658, 0x0659, 0x065A, 0x065B, 0x065D, 0x065E, 0x06D6,
	0x06D7, 0x06D8, 0x06D9, 0x06DA, 0x06DB, 0x06DC, 0x06DF, 0x06E0, 0x06E1, 0x06E2,
	0x06E4, 0x06E7, 0x06E8, 0x06EB, 0x06EC, 0x0730, 0x0732, 0x0733, 0x0735, 0x0736,
	0x073A, 0x073D, 0x073F, 0x0740, 0x0741, 0x0743, 0x0745, 0x0747, 0x0749, 0x074A,
	0x07EB, 0x07EC, 0x07ED, 0x07EE, 0x07EF, 0x07F0, 0x07F1, 0x07F3, 0x0816, 0x0817,
	0x0818, 0x0819, 0x081B, 0x081C, 0x081D, 0x081E, 0x081F, 0x0820, 0x0821, 0x0822,
	0x0823, 0x0825, 0x0826, 0x0827, 0x0829, 0x082A, 0x082B, 0x082C, 0x082D, 0x0951,
	0x0953, 0x0954, 0x0F82, 0x0F83, 0x0F86, 0x0F87, 0x135D, 0x135E, 0x135F, 0x17DD,
	0x193A, 0x1A17, 0x1A75, 0x1A76, 0x1A77, 0x1A78, 0x1A79, 0x1A7A, 0x1A7B, 0x1A7C,
	0x1B6B, 0x1B6D, 0x1B6E, 0x1B6F, 0x1B70, 0x1B71, 0x1B72, 0x1B73, 0x1CD0, 0x1CD1,
	0x1CD2, 0x1CDA, 0x1CDB, 0x1CE0, 0x1DC0, 0x1DC1, 0x1DC3, 0x1DC4, 0x1DC5, 0x1DC6,
	0x1DC7, 0x1DC8, 0x1DC9, 0x1DCB, 0x1DCC, 0x1DD1, 0x1DD2, 0x1DD3, 0x1DD4, 0x1DD5,
	0x1DD6, 0x1DD7, 0x1DD8, 0x1DD9, 0x1DDA, 0x1DDB, 0x1DDC, 0x1DDD, 0x1DDE, 0x1DDF,
	0x1DE0, 0x1DE1, 0x1DE2, 0x1DE3, 0x1DE4, 0x1DE5, 0x1DE6, 0x1DFE, 0x20D0, 0x20D1,
	0x20D4, 0x20D5, 0x20D6, 0x20D7, 0x20DB, 0x20DC, 0x20E1, 0x20E7, 0x20E9, 0x20F0,
	0x2CEF, 0x2CF0, 0x2CF1, 0x2DE0, 0x2DE1, 0x2DE2, 0x2DE3, 0x2DE4, 0x2DE5, 0x2DE6,
	0x2DE7, 0x2DE8, 0x2DE9, 0x2DEA, 0x2DEB, 0x2DEC, 0x2DED, 0x2DEE, 0x2DEF, 0x2DF0,
	0x2DF1, 0x2DF2, 0x2DF3, 0x2DF4, 0x2DF5, 0x2DF6, 0x2DF7, 0x2DF8, 0x2DF9, 0x2DFA,
	0x2DFB, 0x2DFC, 0x2DFD, 0x2DFE, 0x2DFF, 0xA66F, 0xA67C, 0xA67D, 0xA6F0, 0xA6F1,
	0xA8E0, 0xA8E1, 0xA8E2, 0xA8E3, 0xA8E4, 0xA8E5, 0xA8E6, 0xA8E7, 0xA8E8, 0xA8E9,
	0xA8EA, 0xA8EB, 0xA8EC, 0xA8ED, 0xA8EE, 0xA8EF, 0xA8F0, 0xA8F1, 0xAAB0, 0xAAB2,
	0xAAB3, 0xAAB7, 0xAAB8, 0xAABE, 0xAABF, 0xAAC1, 0xFB1E, 0xFE20, 0xFE21, 0xFE22,
	0xFE23, 0xFE24, 0xFE25, 0xFE26, 0x10A0F, 0x10A38, 0x1D185, 0x1D186, 0x1D187, 0x1D188,
	0x1D189, 0x1D1AA, 0x1D1AB, 0x1D1AC, 0x1D1AD, 0x1D242, 0x1D243, 0x1D244,
}

// PlaceholderRune is the kitty graphics protocol's unicode placeholder
// (U+10EEEE). Each cell whose content is this rune carries an image
// reference in its SGR foreground color (24-bit RGB encoding the image
// ID); any downstream pass that mutates cell colors must leave these
// cells alone or the encoded ID will change and the terminal will
// resolve a different (or non-existent) image. Exported so the
// overlay/dim pipeline can detect these cells without taking a heavy
// dependency on internal/image's renderer.
const PlaceholderRune = '\U0010EEEE'

func inTmux() bool {
	return os.Getenv("TMUX") != ""
}

func wrapForTmux(seq string) string {
	return "\x1bPtmux;" + strings.ReplaceAll(seq, "\x1b", "\x1b\x1b") + "\x1b\\"
}

func writeKittySequence(w io.Writer, seq string) error {
	_, err := io.WriteString(w, forTerminal(seq))
	return err
}

// forTerminal returns seq as it must reach the terminal: wrapped for
// tmux passthrough when running inside tmux, unchanged otherwise.
func forTerminal(seq string) string {
	if inTmux() {
		return wrapForTmux(seq)
	}
	return seq
}

// KittyRenderer encodes images via the kitty graphics protocol with
// unicode-placeholder placement.
type KittyRenderer struct {
	registry *Registry

	// mu protects geometry and coordinates payload admission with upload
	// completion. Neither encoding nor writing to the terminal holds it.
	mu sync.Mutex

	// Placeholders are immutable and can be rebuilt after eviction.
	placeholders *memcache.Cache[placeholderKey, []string]

	// Reuse encoded uploads for pending renders. Each OnFlush holds its
	// own reference so eviction or a different flush cannot invalidate it.
	payloads *memcache.Cache[placeholderKey, string]

	// Keep geometry for the full lifetime of the ID. KittyEmulated needs
	// the original pixel dimensions to crop uploads even after font zoom.
	geometry map[uint32]ImageGeometry
}

// ImageGeometry is an uploaded kitty image's cell footprint and pixel
// size.
type ImageGeometry struct {
	Cols, Rows int
	PxW, PxH   int
}

// Geometry returns the cell footprint and pixel dimensions chosen for id,
// or false if this renderer never prepared its upload.
func (k *KittyRenderer) Geometry(id uint32) (ImageGeometry, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	g, ok := k.geometry[id]
	return g, ok
}

// Both memos key by image ID and target cells.
type placeholderKey struct {
	id     uint32
	cellsX int
	cellsY int
}

const (
	kittyPayloadBudget     = 10 << 20
	kittyPlaceholderBudget = 2 << 20
)

// NewKittyRenderer constructs a kitty renderer backed by the given registry.
func NewKittyRenderer(reg *Registry) *KittyRenderer {
	return &KittyRenderer{
		registry:     reg,
		placeholders: memcache.New[placeholderKey, []string](kittyPlaceholderBudget),
		payloads:     memcache.New[placeholderKey, string](kittyPayloadBudget),
		geometry:     map[uint32]ImageGeometry{},
	}
}

// Render is the convenience path for one-off renders.
// Use RenderKey when distinct images may share the same dimensions.
func (k *KittyRenderer) Render(img image.Image, target image.Point) Render {
	key := fmt.Sprintf("anon-%v-%dx%d", img.Bounds(), target.X, target.Y)
	return k.RenderKey(key, img, target)
}

// RenderKey renders src under a stable key. The same key and target must
// refer to the same image. Until one upload succeeds, each render includes
// its own OnFlush; subsequent renders reuse the ID without uploading again.
func (k *KittyRenderer) RenderKey(key string, src image.Image, target image.Point) Render {
	if src == nil || target.X <= 0 || target.Y <= 0 {
		reason := "no_source"
		if src != nil {
			reason = "zero_target"
		}
		debuglog.ImgRender("kitty.RenderKey: key=%s target=(%d,%d) abort reason=%s",
			key, target.X, target.Y, reason)
		return Render{Cells: target}
	}

	id, fresh := k.registry.Lookup(key, target)

	// Cache only the deterministic placeholder lines, not source pixels.
	phKey := placeholderKey{id: id, cellsX: target.X, cellsY: target.Y}
	lines, phHit := k.placeholders.Get(phKey)
	if !phHit {
		var lineBytes int64
		lines, lineBytes = buildPlaceholderLines(id, target)
		k.placeholders.Set(phKey, lines, int64(unsafe.Sizeof(phKey))+lineBytes)
	}
	debuglog.ImgRender("kitty.RenderKey: key=%s target=(%d,%d) image_id=%d fresh=%v lines=%d ph_cache=%v",
		key, target.X, target.Y, id, fresh, len(lines), phHit)

	r := Render{
		Cells:    target,
		Lines:    lines,
		Fallback: lines,
		ID:       id,
	}
	if !fresh {
		return r
	}

	payload, payloadHit := k.payloads.Get(phKey)
	if !payloadHit {
		g := k.uploadGeometry(id, target)
		bounds := src.Bounds()
		if bounds.Dx() != g.PxW || bounds.Dy() != g.PxH {
			// Keep alpha so transparent pixels show the cell background.
			resized := image.NewRGBA(image.Rect(0, 0, g.PxW, g.PxH))
			draw.BiLinear.Scale(resized, resized.Bounds(), src, bounds, draw.Over, nil)
			src = resized
		}
		var pngBuf bytes.Buffer
		if err := imgpng.Encode(&pngBuf, src); err != nil {
			// No upload is possible. Keep the placeholder footprint.
			return r
		}
		payload = base64.StdEncoding.EncodeToString(pngBuf.Bytes())

		k.mu.Lock()
		// A pending flush may have succeeded while this render encoded.
		// Do not put bytes back into the memo after successful delivery.
		if _, pending := k.registry.Lookup(key, target); pending {
			cost := int64(unsafe.Sizeof(phKey)+unsafe.Sizeof(payload)) + int64(len(payload))
			k.payloads.Set(phKey, payload, cost)
		}
		k.mu.Unlock()
	}

	r.payloadBytes = int64(len(payload))
	var flushMu sync.Mutex
	r.OnFlush = func(w io.Writer) error {
		flushMu.Lock()
		defer flushMu.Unlock()
		if payload == "" {
			return nil
		}
		debuglog.ImgRender("kitty.OnFlush: image_id=%d cells=(%d,%d) payload_len=%d payload_cache=%v",
			id, target.X, target.Y, len(payload), payloadHit)
		if err := emitKittyUpload(w, id, payload, target.X, target.Y); err != nil {
			return err
		}
		payload = ""
		k.mu.Lock()
		k.registry.MarkUploaded(id)
		k.payloads.Delete(phKey)
		k.mu.Unlock()
		return nil
	}
	return r
}

func (k *KittyRenderer) uploadGeometry(id uint32, target image.Point) ImageGeometry {
	k.mu.Lock()
	defer k.mu.Unlock()
	if g, ok := k.geometry[id]; ok {
		return g
	}
	// Use measured cell pixels on the first encode. An evicted pending
	// upload must still encode at the same dimensions as existing flushes.
	cw, ch := measuredCellPixels()
	g := ImageGeometry{Cols: target.X, Rows: target.Y, PxW: target.X * cw, PxH: target.Y * ch}
	k.geometry[id] = g
	return g
}

// emitKittyUpload writes the kitty graphics protocol APC sequence to
// transmit a PNG image and create a virtual placement of size cols×rows
// for unicode-placeholder rendering.
//
// The first chunk uses `a=T` ("transmit AND display") with `U=1`
// (unicode-placeholder mode), `c=<cols>` and `r=<rows>` to define the
// virtual placement's cell footprint. `q=2` suppresses kitty's reply.
// Continuation chunks omit those keys and only carry `m=<more>`.
//
// Per kitty protocol, payloads larger than 4096 base64 bytes must be
// chunked. The final chunk has m=0 to mark the end.
//
// Reference: https://sw.kovidgoyal.net/kitty/graphics-protocol/#unicode-placeholders
//
// The upload is preceded by `a=d,d=I` for the same id, which drops every
// existing placement of it. Ids restart at 2 each run, so a terminal can
// still hold placements an earlier slk process made under this id at a
// different c×r. Ghostty (through 1.3.x) keeps them across a re-transmit
// and sizes placeholder cells from whichever virtual placement it finds
// first, which fitted the image preview and avatars into a 2x1 emoji's
// grid.
//
// The whole upload must be emitted in one Write. Continuation chunks
// carry no image id, while KittyOutput serializes individual Write
// calls rather than complete uploads.
//
// Under KittyEmulated the upload only transmits (a=t): there is no
// virtual placement to create, and the App paints direct placements
// itself. It also skips the a=d,d=I prefix, because on WezTerm that
// deletes every placement of the id already on screen, which the
// painter believes are still there. Re-transmitting an id replaces its
// data without touching its placements, and the registry can hand out
// a fresh upload for an id more than once (one closure per RenderKey
// call, until MarkUploaded).
func emitKittyUpload(w io.Writer, id uint32, payload string, cols, rows int) error {
	const chunk = 4096
	emulated := KittyPlacementMode() == KittyEmulated
	var sb strings.Builder
	if !emulated {
		sb.WriteString(forTerminal(fmt.Sprintf("\x1b_Ga=d,d=I,i=%d,q=2\x1b\\", id)))
	}
	for i := 0; i < len(payload); i += chunk {
		end := i + chunk
		more := 1
		if end >= len(payload) {
			end = len(payload)
			more = 0
		}
		var hdr string
		switch {
		case i == 0 && emulated:
			hdr = fmt.Sprintf("a=t,f=100,t=d,i=%d,q=2,m=%d", id, more)
		case i == 0:
			hdr = fmt.Sprintf("a=T,f=100,t=d,i=%d,U=1,c=%d,r=%d,q=2,m=%d", id, cols, rows, more)
		default:
			hdr = fmt.Sprintf("m=%d", more)
		}
		sb.WriteString(forTerminal(fmt.Sprintf("\x1b_G%s;%s\x1b\\", hdr, payload[i:end])))
	}
	n, err := io.WriteString(w, sb.String())
	if err == nil && n != sb.Len() {
		return io.ErrShortWrite
	}
	return err
}

func buildPlaceholderLines(id uint32, cells image.Point) ([]string, int64) {
	// Per kitty spec: image ID is encoded in the foreground color as a
	// 24-bit number. In truecolor SGR \e[38;2;R;G;Bm the natural
	// interpretation is (R << 16) | (G << 8) | B, so R = byte 2 (high),
	// G = byte 1, B = byte 0 (low). Verified against the spec's worked
	// example: ID 42 in 256-color mode is \e[38;5;42m, which means the
	// truecolor equivalent is \e[38;2;0;0;42m (low byte → B), NOT
	// \e[38;2;42;0;0m. The high byte (byte 3) of a >24-bit ID would
	// require the optional third diacritic; we don't need that since
	// our IDs are well under 2^24.
	r := byte((id >> 16) & 0xFF)
	g := byte((id >> 8) & 0xFF)
	b := byte(id & 0xFF)
	sgr := fmt.Sprintf("\x1b[38;2;%d;%d;%dm", r, g, b)
	reset := "\x1b[39m"

	lines := make([]string, cells.Y)
	lineBytes := int64(unsafe.Sizeof(lines)) + int64(cells.Y)*int64(unsafe.Sizeof(""))
	for row := 0; row < cells.Y; row++ {
		var sb strings.Builder
		sb.WriteString(sgr)
		rowDia := diacritic(row)
		for col := 0; col < cells.X; col++ {
			sb.WriteRune(PlaceholderRune)
			sb.WriteRune(rowDia)
			sb.WriteRune(diacritic(col))
		}
		sb.WriteString(reset)
		lines[row] = sb.String()
		lineBytes += int64(sb.Cap())
	}
	return lines, lineBytes
}

func diacritic(i int) rune {
	if i < 0 || i >= len(kittyDiacritics) {
		return kittyDiacritics[0]
	}
	return kittyDiacritics[i]
}
