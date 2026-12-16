package image

import (
	"bytes"
	"image"
	"image/color"
	"strings"
	"testing"
)

func TestImageBytesCountsPixelBacking(t *testing.T) {
	r := image.Rect(0, 0, 16, 8)
	tests := []struct {
		name  string
		img   image.Image
		empty image.Image
		want  int64
	}{
		{"RGBA spare capacity", &image.RGBA{Pix: make([]byte, 4, 4096), Stride: 4, Rect: image.Rect(0, 0, 1, 1)}, &image.RGBA{}, 4096},
		{"YCbCr planes", image.NewYCbCr(r, image.YCbCrSubsampleRatio420), &image.YCbCr{}, 192},
		{"NRGBA64", image.NewNRGBA64(r), &image.NRGBA64{}, 1024},
		{"Gray", image.NewGray(r), &image.Gray{}, 128},
		{"Gray16", image.NewGray16(r), &image.Gray16{}, 256},
		{"Paletted", image.NewPaletted(r, nil), &image.Paletted{}, 128},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := imageBytes(tt.img) - imageBytes(tt.empty); got != tt.want {
				t.Errorf("pixel backing charge = %d bytes, want %d", got, tt.want)
			}
		})
	}
}

func TestImageBytesCountsPaletteBacking(t *testing.T) {
	r := image.Rect(0, 0, 1, 1)
	palette := make(color.Palette, 128)
	withoutPalette := imageBytes(image.NewPaletted(r, nil))
	withPalette := imageBytes(image.NewPaletted(r, palette))
	if got := withPalette - withoutPalette; got < 128*8 {
		t.Errorf("palette charge = %d bytes, want at least %d", got, 128*8)
	}
}

func TestRenderBytesCountsFallbackOnlyWhenSeparate(t *testing.T) {
	lines := []string{strings.Repeat("a", 1024)}
	withoutFallback := renderBytes(Render{Lines: lines})
	if got := withoutFallback - renderBytes(Render{}); got < 1024 {
		t.Errorf("line charge = %d bytes, want at least 1024", got)
	}
	if got := renderBytes(Render{Lines: lines, Fallback: lines}); got != withoutFallback {
		t.Errorf("aliased fallback changed charge from %d to %d bytes", withoutFallback, got)
	}
	fallback := []string{strings.Repeat("b", 257)}
	if got := renderBytes(Render{Lines: lines, Fallback: fallback}) - withoutFallback; got < 257 {
		t.Errorf("separate fallback charge = %d bytes, want at least 257", got)
	}
}

func TestSixelRenderChargesPayload(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 2, 2))
	r := NewSixelRenderer().Render(src, image.Pt(1, 1))
	if r.OnFlush == nil {
		t.Fatal("sixel render has no payload")
	}
	var out bytes.Buffer
	if err := r.OnFlush(&out); err != nil {
		t.Fatal(err)
	}
	if out.Len() == 0 {
		t.Fatal("sixel encoder emitted no bytes")
	}
	textOnly := Render{Cells: r.Cells, Lines: r.Lines, Fallback: r.Fallback}
	if got := renderBytes(r) - renderBytes(textOnly); got < int64(out.Len()) {
		t.Errorf("payload charge = %d bytes, emitted %d bytes", got, out.Len())
	}
}

func TestSixelRenderAtTargetSizePreservesSource(t *testing.T) {
	cw, ch := measuredCellPixels()
	origin := image.Pt(7, 11)
	src := image.NewRGBA(image.Rectangle{Min: origin, Max: origin.Add(image.Pt(cw, ch))})
	original := color.RGBA{R: 80, A: 160}
	src.SetRGBA(origin.X, origin.Y, original)
	NewSixelRenderer().Render(src, image.Pt(1, 1))
	if got := src.RGBAAt(origin.X, origin.Y); got != original {
		t.Errorf("source pixel after sixel encoding = %v, want %v", got, original)
	}
}
