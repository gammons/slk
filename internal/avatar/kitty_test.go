package avatar

import (
	"bytes"
	"image"
	imgcolor "image/color"
	imgpng "image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	imgpkg "github.com/gammons/slk/internal/image"
)

// TestRender_KittyAvatarUploadsAndPlaceholders asserts that, when the
// cache is configured for kitty rendering, PreloadSync writes a kitty
// graphics upload escape (\x1b_G ... \x1b\\) to the side-channel
// writer and stores a render string composed of unicode-placeholder
// cells (U+10EEEE) at the avatar's 4x2 cell footprint.
//
// We don't assert on byte-exact contents — kitty rendering depends on
// the registry's auto-assigned image ID, which varies between test
// runs — but we do verify the structural shape:
//   - the upload escape appears on the kitty side channel,
//   - the rendered string contains the placeholder rune,
//   - the rendered string spans exactly AvatarRows lines.
func TestRender_KittyAvatarUploadsAndPlaceholders(t *testing.T) {
	t.Setenv("TMUX", "")
	src := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			src.Set(x, y, imgcolor.RGBA{uint8(x * 8), uint8(y * 8), 64, 255})
		}
	}
	var buf bytes.Buffer
	imgpng.Encode(&buf, src)
	pngBytes := buf.Bytes()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(pngBytes)
	}))
	defer srv.Close()

	cache, err := imgpkg.NewCache(t.TempDir(), 10)
	if err != nil {
		t.Fatal(err)
	}
	fetcher := imgpkg.NewFetcher(cache, http.DefaultClient)

	// Capture the kitty side channel for assertions. The renderer
	// writes the upload escape directly to imgpkg.KittyOutput
	// because lipgloss/bubbletea strip APC sequences embedded in
	// rendered strings.
	saved := imgpkg.KittyOutput
	defer func() { imgpkg.KittyOutput = saved }()
	var sideCh bytes.Buffer
	imgpkg.KittyOutput = &sideCh

	kitty := imgpkg.NewKittyRenderer(imgpkg.NewRegistry())
	c := NewCache(fetcher, kitty, true)
	c.PreloadSync("U_KITTY", srv.URL)
	got := c.Get("U_KITTY")

	if got == "" {
		t.Fatal("expected non-empty kitty avatar render")
	}
	// Placeholder rune present on every row.
	if !strings.ContainsRune(got, '\U0010EEEE') {
		t.Errorf("expected kitty placeholder rune in render, got %q", got)
	}
	// AvatarRows lines (one newline separator).
	if nl := strings.Count(got, "\n"); nl != AvatarRows-1 {
		t.Errorf("expected %d newlines, got %d (render: %q)", AvatarRows-1, nl, got)
	}
	// Upload escape on side channel.
	if !strings.HasPrefix(sideCh.String(), "\x1b_G") {
		t.Errorf("expected kitty graphics upload (\\e_G) on side channel, got %d bytes starting with %q",
			sideCh.Len(), sideCh.String()[:min(20, sideCh.Len())])
	}
	if !strings.Contains(sideCh.String(), "U=1") {
		t.Error("expected U=1 (unicode placeholder) in upload escape")
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// TestGetSmall_RenderedOnFirstUse: preloading uploads only the full
// avatar; the reply-row size is built and uploaded by the first GetSmall.
func TestGetSmall_RenderedOnFirstUse(t *testing.T) {
	t.Setenv("TMUX", "")
	var buf bytes.Buffer
	imgpng.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 32, 32)))
	pngBytes := buf.Bytes()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(pngBytes)
	}))
	defer srv.Close()
	cache, err := imgpkg.NewCache(t.TempDir(), 10)
	if err != nil {
		t.Fatal(err)
	}
	saved := imgpkg.KittyOutput
	defer func() { imgpkg.KittyOutput = saved }()
	var sideCh bytes.Buffer
	imgpkg.KittyOutput = &sideCh

	c := NewCache(imgpkg.NewFetcher(cache, http.DefaultClient), imgpkg.NewKittyRenderer(imgpkg.NewRegistry()), true)
	if got := c.GetSmall("U1"); got != "" {
		t.Fatalf("GetSmall before the avatar loaded = %q, want empty", got)
	}
	c.PreloadSync("U1", srv.URL)
	if got := strings.Count(sideCh.String(), "U=1"); got != 1 {
		t.Fatalf("preload made %d kitty uploads, want only the full avatar", got)
	}
	afterPreload := sideCh.Len()
	small := c.GetSmall("U1")
	if !strings.ContainsRune(small, '\U0010EEEE') || sideCh.Len() == afterPreload {
		t.Fatalf("first GetSmall = %q with %d new upload bytes, want placeholders and an upload", small, sideCh.Len()-afterPreload)
	}
	afterFirst := sideCh.Len()
	if again := c.GetSmall("U1"); again != small || sideCh.Len() != afterFirst {
		t.Errorf("second GetSmall re-rendered or re-uploaded")
	}
}

func TestGetSmall_UsesFetchedVariantAfterRedirect(t *testing.T) {
	t.Setenv("TMUX", "")
	var png bytes.Buffer
	if err := imgpng.Encode(&png, image.NewRGBA(image.Rect(0, 0, 16, 16))); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/avatar_72.png", "/avatar_original.png"} {
		t.Run(path, func(t *testing.T) {
			requests := &pathLog{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.add(r.URL.Path)
				switch r.URL.Path {
				case path:
					http.Redirect(w, r, "/actual.png", http.StatusFound)
				case "/actual.png":
					w.Header().Set("Content-Type", "image/png")
					_, _ = w.Write(png.Bytes())
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			var sideCh bytes.Buffer
			saved := imgpkg.KittyOutput
			defer func() { imgpkg.KittyOutput = saved }()
			imgpkg.KittyOutput = &sideCh
			c := newCacheForTest(refreshFetcher(t), imgpkg.NewKittyRenderer(imgpkg.NewRegistry()), true, 0, 1)
			c.sizeURL = testSizeURL
			c.PreloadSync("U1", srv.URL+"/avatar_original.png")
			before := len(requests.get())
			if got := c.GetSmall("U1"); !strings.ContainsRune(got, '\U0010EEEE') {
				t.Fatalf("GetSmall did not use the fetched variant %s: %q", path, got)
			}
			if got := len(requests.get()); got != before {
				t.Fatalf("GetSmall made %d extra HTTP requests", got-before)
			}
		})
	}
}
