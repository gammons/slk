// Package image renders bitmap images for terminal display via three
// protocols: kitty graphics (preferred), sixel, and unicode half-block.
// The package also owns image fetching, decoding, downscaling, and the
// on-disk cache shared with the avatar subsystem.
package image

import (
	"image"
	"image/color"
	"io"
	"math"
	"os"
	"sync"
	"unsafe"
)

// Protocol enumerates the rendering protocols this package can emit.
type Protocol int

const (
	// ProtoOff disables image rendering; consumers should fall back to text.
	ProtoOff Protocol = iota
	// ProtoHalfBlock uses the ▀ upper-half-block character with 24-bit color.
	ProtoHalfBlock
	// ProtoSixel uses the DEC sixel protocol.
	ProtoSixel
	// ProtoKitty uses the kitty graphics protocol with unicode
	// placeholders, resolved by the terminal or, on terminals without
	// them, by slk (see KittyPlacement).
	ProtoKitty
)

// String returns a human-readable protocol name (used in logs and config).
func (p Protocol) String() string {
	switch p {
	case ProtoOff:
		return "off"
	case ProtoHalfBlock:
		return "halfblock"
	case ProtoSixel:
		return "sixel"
	case ProtoKitty:
		return "kitty"
	default:
		return "unknown"
	}
}

// Render is one renderer's output for a single image at a single target size.
// Lines and Fallback are always exactly Cells.Y rows long and each row is
// Cells.X cells wide (per lipgloss.Width). The messages-pane render cache
// treats Lines like any other text content.
type Render struct {
	// Cells is the (cols, rows) footprint in terminal cells.
	Cells image.Point

	// Lines is the per-row text/escape content baked into the message cache.
	Lines []string

	// Fallback is the half-block equivalent used when partial visibility
	// prevents the primary protocol from emitting (sixel only). For
	// half-block and kitty renders, Fallback equals Lines.
	Fallback []string

	// OnFlush is an optional pre-frame side effect (kitty image upload).
	// Called at most once per frame across all rendered images. Idempotent.
	OnFlush func(io.Writer) error

	// ID is a protocol-specific image ID. Zero when the protocol has no
	// notion of a stable image identifier.
	ID uint32

	// payloadBytes counts the protocol bytes retained by OnFlush.
	payloadBytes int64
}

// imageBytes estimates a decoded image's retained memory. Use the backing
// slice capacities rather than its visible bounds for standard pixel formats.
func imageBytes(img image.Image) int64 {
	const overhead = 160 // Image header and a small allowance for bookkeeping.
	switch img := img.(type) {
	case nil:
		return 0
	case *image.Uniform:
		return overhead
	case *image.RGBA:
		return overhead + int64(cap(img.Pix))
	case *image.NRGBA:
		return overhead + int64(cap(img.Pix))
	case *image.RGBA64:
		return overhead + int64(cap(img.Pix))
	case *image.NRGBA64:
		return overhead + int64(cap(img.Pix))
	case *image.CMYK:
		return overhead + int64(cap(img.Pix))
	case *image.Gray:
		return overhead + int64(cap(img.Pix))
	case *image.Gray16:
		return overhead + int64(cap(img.Pix))
	case *image.Alpha:
		return overhead + int64(cap(img.Pix))
	case *image.Alpha16:
		return overhead + int64(cap(img.Pix))
	case *image.Paletted:
		// In addition to the interface slots, allow for a boxed 64-bit color per slot.
		const colorBytes = int64(unsafe.Sizeof(color.Color(nil))) + 8
		return overhead + int64(cap(img.Pix)) + int64(cap(img.Palette))*colorBytes
	case *image.YCbCr:
		return overhead + int64(cap(img.Y)) + int64(cap(img.Cb)) + int64(cap(img.Cr))
	case *image.NYCbCrA:
		return overhead + int64(cap(img.Y)) + int64(cap(img.Cb)) + int64(cap(img.Cr)) + int64(cap(img.A))
	default:
		// Unknown layouts get an RGBA64-sized estimate. Saturate rather than
		// wrapping if a synthetic image reports extremely large bounds.
		b := img.Bounds()
		if b.Empty() {
			return overhead
		}
		w, h := uint64(b.Max.X)-uint64(b.Min.X), uint64(b.Max.Y)-uint64(b.Min.Y)
		if h > (math.MaxInt64-overhead)/8/w {
			return math.MaxInt64
		}
		return overhead + 8*int64(w*h)
	}
}

// renderBytes estimates memory retained by a render and its flush callback.
func renderBytes(r Render) int64 {
	lines, fallback := r.Lines, r.Fallback
	// Kitty and half-block reuse the same row backing for both views.
	if unsafe.SliceData(lines) == unsafe.SliceData(fallback) {
		if cap(fallback) > cap(lines) {
			lines = fallback
		}
		fallback = nil
	}
	return int64(unsafe.Sizeof(r)) + renderLineBytes(lines) + renderLineBytes(fallback) + r.payloadBytes
}

func renderLineBytes(lines []string) int64 {
	cost := int64(cap(lines)) * int64(unsafe.Sizeof(""))
	for _, line := range lines[:cap(lines)] {
		cost += int64(len(line))
	}
	return cost
}

// Renderer encodes an in-memory image into a Render at a target cell footprint.
type Renderer interface {
	Render(img image.Image, target image.Point) Render
}

// RenderImage encodes img at target cells using the given protocol's renderer.
// Returns a zero Render if proto == ProtoOff.
func RenderImage(proto Protocol, img image.Image, target image.Point) Render {
	switch proto {
	case ProtoOff:
		return Render{Cells: target}
	case ProtoHalfBlock:
		return HalfBlockRenderer{}.Render(img, target)
	case ProtoSixel:
		return sixelRenderer.Render(img, target)
	case ProtoKitty:
		return kittyRenderer.Render(img, target)
	}
	return Render{}
}

// Package-level renderers share the kitty registry across callers.
var (
	registry                       = NewRegistry()
	kittyRendererInstance          = NewKittyRenderer(registry)
	kittyRenderer         Renderer = kittyRendererInstance
	sixelRenderer         Renderer = NewSixelRenderer()
)

// KittyRendererInstance returns the shared renderer for callers that use
// RenderKey with stable image keys.
func KittyRendererInstance() *KittyRenderer {
	return kittyRendererInstance
}

// KittyOutput is the writer that receives kitty graphics-protocol APC
// upload escapes. In production it's os.Stdout (bubbletea's terminal),
// wrapped in a mutex-serialized writer so concurrent goroutines (the
// bubbletea View() loop and avatar.Cache worker-pool goroutines) can
// safely write to it without interleaving partial APC sequences. A
// single kitty image upload runs into hundreds of KB of escape data
// (chunked at 4096 base64 bytes per APC), and a byte-level interleave
// from a competing writer corrupts the protocol stream and leaves the
// terminal in an unknown state.
//
// Tests override it to capture and assert; call SerializeOutput on
// your test buffer if you need the same atomicity guarantee.
//
// We use a side-channel writer rather than embedding the bytes in
// View()'s return string because lipgloss / bubbletea v2 mangle APC
// sequences embedded in line content.
var KittyOutput io.Writer = SerializeOutput(os.Stdout)

// serializedWriter wraps an io.Writer with a mutex so concurrent
// callers can't interleave their byte streams. See KittyOutput.
type serializedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

// SerializeOutput wraps w in a mutex-serialized writer. Concurrent
// Write calls block on the mutex, so each call's payload lands as a
// contiguous run with no interleaving from other goroutines. Use this
// when wrapping a buffer in tests that exercise concurrent kitty
// emission paths.
func SerializeOutput(w io.Writer) io.Writer {
	return &serializedWriter{w: w}
}

func (s *serializedWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}
