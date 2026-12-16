// internal/image/kitty_cellpx_test.go
//
// Kitty places by cell (c=<cols>,r=<rows>), so the cell size does not
// affect WHERE an image lands — but it decides how many pixels the
// terminal has to scale across those cells. Encoding against a cell
// smaller than the real one hands the terminal a low-resolution source
// which it then upscales. See measuredCellPixels.
package image

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	imgpng "image/png"
	"io"
	"strings"
	"testing"
)

// kittyUploadPNG reads the PNG payload sent to the terminal, without
// depending on where the renderer keeps pending uploads.
func kittyUploadPNG(t *testing.T, r Render) io.Reader {
	t.Helper()
	t.Setenv("TMUX", "")
	if r.OnFlush == nil {
		t.Fatal("missing Kitty upload")
	}
	var wire bytes.Buffer
	if err := r.OnFlush(&wire); err != nil {
		t.Fatal(err)
	}
	var payload strings.Builder
	for _, seq := range strings.Split(wire.String(), "\x1b\\") {
		if !strings.HasPrefix(seq, "\x1b_G") {
			continue
		}
		if _, chunk, ok := strings.Cut(seq, ";"); ok {
			payload.WriteString(chunk)
		}
	}
	return base64.NewDecoder(base64.StdEncoding, strings.NewReader(payload.String()))
}

func decodedPayloadSize(t *testing.T, r Render) (int, int) {
	t.Helper()
	cfg, err := imgpng.DecodeConfig(kittyUploadPNG(t, r))
	if err != nil {
		t.Fatalf("payload is not a decodable PNG: %v", err)
	}
	return cfg.Width, cfg.Height
}

func solidTestImage(w, h int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 200, G: 100, B: 50, A: 255})
		}
	}
	return img
}

func TestKittyPayload_EncodesAtMeasuredCellSize(t *testing.T) {
	resetCellPixels(t)
	SetCellPixels(14, 34)
	t.Cleanup(func() { resetCellPixels(t) })

	k := NewKittyRenderer(NewRegistry())
	src := solidTestImage(1024, 328)

	target := image.Pt(40, 10)
	w, h := decodedPayloadSize(t, k.RenderKey("k", src, target))

	if wantW, wantH := 40*14, 10*34; w != wantW || h != wantH {
		t.Errorf("payload = %dx%d, want %dx%d (target cells x measured cell size)", w, h, wantW, wantH)
	}
}

// With no measurement the 8x16 fallback keeps the previous behaviour,
// so terminals that answer nothing render exactly as before.
func TestKittyPayload_FallsBackTo8x16(t *testing.T) {
	resetCellPixels(t)

	k := NewKittyRenderer(NewRegistry())
	src := solidTestImage(1024, 328)

	target := image.Pt(40, 10)
	w, h := decodedPayloadSize(t, k.RenderKey("k", src, target))

	if wantW, wantH := 40*8, 10*16; w != wantW || h != wantH {
		t.Errorf("payload = %dx%d, want the %dx%d fallback", w, h, wantW, wantH)
	}
}

func TestKittyPayload_ExactSizePreservesUnassociatedAlpha(t *testing.T) {
	resetCellPixels(t)
	t.Cleanup(func() { resetCellPixels(t) })
	src := image.NewNRGBA(image.Rect(3, 5, 11, 21))
	want := color.NRGBA{R: 217, G: 93, B: 35, A: 1}
	src.SetNRGBA(4, 6, want)

	k := NewKittyRenderer(NewRegistry())
	r := k.RenderKey("alpha", src, image.Pt(1, 1))
	got, err := imgpng.Decode(kittyUploadPNG(t, r))
	if err != nil {
		t.Fatal(err)
	}
	if pixel := color.NRGBAModel.Convert(got.At(1, 1)); pixel != want {
		t.Fatalf("PNG pixel = %v, want %v", pixel, want)
	}
}

// The regression this fixes: on a HiDPI cell the old hardcode supplied
// materially fewer pixels than the box could display.
func TestKittyPayload_HiDPIBeatsTheOldHardcode(t *testing.T) {
	target := image.Pt(40, 10)
	src := solidTestImage(1024, 328)

	resetCellPixels(t)
	k1 := NewKittyRenderer(NewRegistry())
	oldW, oldH := decodedPayloadSize(t, k1.RenderKey("k", src, target))

	SetCellPixels(14, 34)
	t.Cleanup(func() { resetCellPixels(t) })
	k2 := NewKittyRenderer(NewRegistry())
	newW, newH := decodedPayloadSize(t, k2.RenderKey("k", src, target))

	if newW <= oldW || newH <= oldH {
		t.Errorf("hidpi payload %dx%d is not sharper than the old %dx%d", newW, newH, oldW, oldH)
	}
}
