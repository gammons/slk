package imgrender

import (
	"context"
	"image"
	"io"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/gammons/slk/internal/config"
	imgpkg "github.com/gammons/slk/internal/image"
	"github.com/gammons/slk/internal/ui/styles"
)

func TestComputeImageTarget_NoThumbs_ReturnsZero(t *testing.T) {
	ctx := ImageContext{CellPixels: image.Pt(8, 16), MaxRows: 20}
	got := computeImageTarget(nil, ctx, 80)
	if got != (image.Point{}) {
		t.Fatalf("expected zero point for empty thumbs, got %+v", got)
	}
}

func TestComputeImageTarget_ZeroCellPixels_ReturnsZero(t *testing.T) {
	ctx := ImageContext{CellPixels: image.Pt(0, 0), MaxRows: 20}
	got := computeImageTarget([]ThumbSpec{{URL: "u", W: 320, H: 240}}, ctx, 80)
	if got != (image.Point{}) {
		t.Fatalf("expected zero point for zero cell pixels, got %+v", got)
	}
}

func TestComputeImageTarget_LandscapeRespectsWidthCap(t *testing.T) {
	// Wide image: 800x100 with 8x16 cells gives aspect=8 — at MaxRows=20
	// that's 320 cols of unbounded width, but availWidth=40 should cap it.
	ctx := ImageContext{CellPixels: image.Pt(8, 16), MaxRows: 20}
	got := computeImageTarget([]ThumbSpec{{W: 800, H: 100}}, ctx, 40)
	if got.X > 40 {
		t.Fatalf("cols %d exceeds availWidth 40", got.X)
	}
	if got.Y < 1 {
		t.Fatalf("rows %d is below 1", got.Y)
	}
}

func TestComputeImageTarget_PortraitRespectsRowCap(t *testing.T) {
	// Tall image: 100x800 with 8x16 cells. aspect=0.125, cellRatio=0.5.
	// cols = 20 * 0.125 / 0.5 = 5. Within 80-wide pane, no width clamp.
	// Rows stays at MaxRows.
	ctx := ImageContext{CellPixels: image.Pt(8, 16), MaxRows: 20}
	got := computeImageTarget([]ThumbSpec{{W: 100, H: 800}}, ctx, 80)
	if got.Y > 20 {
		t.Fatalf("rows %d exceeds MaxRows 20", got.Y)
	}
	if got.X < 1 {
		t.Fatalf("cols %d below 1", got.X)
	}
}

func TestComputeImageTarget_ColsClampToOneWhenUnderflow(t *testing.T) {
	// Extreme tall/skinny: 1x100000, MaxRows=1. cols would be 0; should clamp to 1.
	ctx := ImageContext{CellPixels: image.Pt(8, 16), MaxRows: 1}
	got := computeImageTarget([]ThumbSpec{{W: 1, H: 100000}}, ctx, 80)
	if got.X != 1 {
		t.Fatalf("expected cols to clamp to 1, got %d", got.X)
	}
}

func TestBuildPlaceholder_FillsTargetRows(t *testing.T) {
	styles.Apply("dark", config.Theme{})
	t.Cleanup(func() { styles.Apply("dark", config.Theme{}) })

	lines := buildPlaceholder("file.png", image.Pt(40, 5))
	if len(lines) != 5 {
		t.Fatalf("expected 5 rows, got %d", len(lines))
	}
	// Each row's printable width should be exactly 40 cells.
	for i, ln := range lines {
		if w := lipgloss.Width(ln); w != 40 {
			t.Fatalf("row %d width = %d, want 40", i, w)
		}
	}
}

func TestBuildPlaceholder_LabelOnMiddleRow(t *testing.T) {
	styles.Apply("dark", config.Theme{})
	t.Cleanup(func() { styles.Apply("dark", config.Theme{}) })

	lines := buildPlaceholder("file.png", image.Pt(40, 5))
	mid := lines[2] // target.Y / 2 = 5/2 = 2
	if !strings.Contains(mid, "Loading file.png") {
		t.Fatalf("middle row missing label, got %q", mid)
	}
}

func TestBuildPlaceholder_TruncatesLongLabel(t *testing.T) {
	styles.Apply("dark", config.Theme{})
	t.Cleanup(func() { styles.Apply("dark", config.Theme{}) })

	long := strings.Repeat("verylongname", 20) + ".png"
	lines := buildPlaceholder(long, image.Pt(20, 3))
	mid := lines[1]
	// Label should be truncated; ellipsis present.
	if !strings.Contains(mid, "…") {
		t.Fatalf("expected truncated label with ellipsis, got %q", mid)
	}
}

type attachmentTestFetcher struct {
	emptyFetcher
	fetch     func(imgpkg.FetchRequest) (imgpkg.FetchResult, error)
	prerender func(string, image.Point, imgpkg.Protocol) (imgpkg.Render, bool)
}

func (f *attachmentTestFetcher) Fetch(_ context.Context, req imgpkg.FetchRequest) (imgpkg.FetchResult, error) {
	return f.fetch(req)
}

func (f *attachmentTestFetcher) Prerendered(key string, target image.Point, proto imgpkg.Protocol) (imgpkg.Render, bool) {
	if f.prerender == nil {
		return imgpkg.Render{}, false
	}
	return f.prerender(key, target, proto)
}

var squareAttachment = Block{
	Kind: "image", FileID: "F1", Name: "cat.png",
	Thumbs: []ThumbSpec{{URL: "https://files.slack.com/cat.png", W: 400, H: 400}},
}

func attachmentContext(f *attachmentTestFetcher) ImageContext {
	return ImageContext{Fetcher: f, Protocol: imgpkg.ProtoHalfBlock, CellPixels: image.Pt(10, 20), MaxRows: 4}
}

func flushAttachment(t *testing.T, flushes []func(io.Writer) error) {
	t.Helper()
	for _, flush := range flushes {
		if err := flush(io.Discard); err != nil {
			t.Fatal(err)
		}
	}
}

func TestColdAttachmentLoadNotifiesEachVisibleMessageAtEachSize(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		requests := make(chan imgpkg.FetchRequest, 8)
		ready := make(chan ImageReadyMsg, 8)
		release := make(chan struct{})
		defer close(release)
		var rendered sync.Map
		f := &attachmentTestFetcher{
			fetch: func(req imgpkg.FetchRequest) (imgpkg.FetchResult, error) {
				requests <- req
				<-release
				rendered.Store(req.CellTarget, imgpkg.Render{Lines: make([]string, req.CellTarget.Y)})
				return imgpkg.FetchResult{}, nil
			},
			prerender: func(_ string, target image.Point, _ imgpkg.Protocol) (imgpkg.Render, bool) {
				v, ok := rendered.Load(target)
				if !ok {
					return imgpkg.Render{}, false
				}
				return v.(imgpkg.Render), true
			},
		}
		ctx := attachmentContext(f)
		ctx.SendMsg = func(msg tea.Msg) { ready <- msg.(ImageReadyMsg) }
		r := NewRenderer()
		r.SetContext(ctx)
		a := r.RenderBlock(squareAttachment, "C1", "1.0", 8, 2, 0, 3)
		b := r.RenderImageRun([]Block{squareAttachment, squareAttachment}, "C1", "2.0", 17, 0)
		c := r.RenderBlock(squareAttachment, "C1", "1.0", 4, 2, 0, 3)
		synctest.Wait()
		if len(requests) != 0 {
			t.Fatal("offscreen entries started attachment loads")
		}
		if a.Height != 4 || a.Hit.RowEndInEntry != 6 || a.Hit.ColEnd != 11 ||
			b.Height != 4 || len(b.Hits) != 2 || b.Hits[1].ColStart != 9 || b.Hits[1].ColEnd != 17 ||
			c.Height != 2 || c.Hit.RowEndInEntry != 4 || c.Hit.ColEnd != 7 {
			t.Fatalf("cold attachments did not reserve their exact footprints: %+v %+v %+v", a.Hit, b.Hits, c.Hit)
		}
		for range 2 {
			flushAttachment(t, a.Flushes)
			flushAttachment(t, b.Flushes)
			flushAttachment(t, c.Flushes)
		}
		synctest.Wait()
		if len(requests) != 2 {
			t.Fatalf("got %d fetches; want one per size across duplicate entries", len(requests))
		}
		targets := map[image.Point]bool{}
		for range 2 {
			req := <-requests
			targets[req.Target] = true
		}
		if !targets[image.Pt(80, 80)] || !targets[image.Pt(40, 40)] {
			t.Fatalf("wrong pixel targets: %v", targets)
		}

		// Completing the two loads must notify both TSes, including the
		// second TS that joined an already-pending load.
		release <- struct{}{}
		release <- struct{}{}
		synctest.Wait()
		if len(ready) != 3 {
			t.Fatalf("got %d ready messages, want one per distinct size/TS", len(ready))
		}
		seen := map[string]int{}
		for range 3 {
			msg := <-ready
			if msg.Key != "F1-400" || msg.Channel != "C1" {
				t.Fatalf("wrong ready route: %+v", msg)
			}
			seen[msg.TS]++
		}
		if seen["1.0"] != 2 || seen["2.0"] != 1 {
			t.Fatalf("wrong completion fan-out: %v", seen)
		}
	})
}

func TestVisibleFlushUsesPrerenderThatArrivedWhileHidden(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ready := make(chan tea.Msg)
		available := false
		f := &attachmentTestFetcher{
			fetch: func(req imgpkg.FetchRequest) (imgpkg.FetchResult, error) {
				t.Errorf("already prerendered thumbnail was fetched: %+v", req)
				return imgpkg.FetchResult{}, imgpkg.ErrNotAllowed
			},
			prerender: func(_ string, _ image.Point, _ imgpkg.Protocol) (imgpkg.Render, bool) {
				return imgpkg.Render{Lines: []string{"prepared"}}, available
			},
		}
		ctx := attachmentContext(f)
		ctx.SendMsg = func(msg tea.Msg) { ready <- msg }
		r := NewRenderer()
		r.SetContext(ctx)
		cold := r.RenderBlock(squareAttachment, "C1", "1.0", 8, 0, 0, 0)
		later := r.RenderBlock(squareAttachment, "C1", "2.0", 8, 0, 0, 0)
		available = true
		takeReady := func(ts string) ImageReadyMsg {
			t.Helper()
			synctest.Wait()
			select {
			case msg := <-ready:
				m := msg.(ImageReadyMsg)
				if m.TS != ts || !m.Current() {
					t.Fatalf("wrong message completed: %+v", m)
				}
				return m
			default:
				t.Fatalf("visible warm entry %s did not get a ready message", ts)
				return ImageReadyMsg{}
			}
		}
		flushAttachment(t, cold.Flushes)
		takeReady("1.0")
		flushAttachment(t, later.Flushes)
		msg := takeReady("2.0")
		rendered := r.RenderBlock(squareAttachment, "C1", "1.0", 8, 0, 0, 0)
		if len(rendered.Lines) != 1 || rendered.Lines[0] != "prepared" {
			t.Fatalf("prerender without a decoded memo was not used: %q", rendered.Lines)
		}
		r.ResetFailed()
		if msg.Current() {
			t.Fatal("queued ready message survived navigation out of its scope")
		}
	})
}

func TestVisibleFlushSkipsStaleAndFailedRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		requests := make(chan imgpkg.FetchRequest, 8)
		release := make(chan struct{})
		defer close(release)
		f := &attachmentTestFetcher{
			fetch: func(req imgpkg.FetchRequest) (imgpkg.FetchResult, error) {
				requests <- req
				<-release
				return imgpkg.FetchResult{}, imgpkg.ErrNotAllowed
			},
		}
		r := NewRenderer()
		ctx := attachmentContext(f)
		r.SetContext(ctx)
		render := func(width int) BlockResult {
			return r.RenderBlock(squareAttachment, "C1", "1.0", width, 0, 0, 0)
		}
		old := render(8)
		flushAttachment(t, render(8).Flushes)
		synctest.Wait()
		r.SetContext(ctx)
		release <- struct{}{}
		synctest.Wait()
		flushAttachment(t, old.Flushes)
		synctest.Wait()
		if len(requests) != 1 {
			t.Fatalf("stale flush started a load; got %d fetches, want 1", len(requests))
		}
		flushAttachment(t, render(8).Flushes)
		synctest.Wait()
		if len(requests) != 2 {
			t.Fatalf("stale failure blocked the current scope; got %d fetches, want 2", len(requests))
		}
		release <- struct{}{}
		synctest.Wait()
		flushAttachment(t, render(8).Flushes)
		flushAttachment(t, render(4).Flushes)
		synctest.Wait()
		if len(requests) != 3 {
			t.Fatalf("failure must suppress only the same size; got %d fetches, want 3", len(requests))
		}
		r.ResetFailed()
		flushAttachment(t, render(8).Flushes)
		synctest.Wait()
		if len(requests) != 4 {
			t.Fatalf("navigation must permit retry; got %d fetches, want 4", len(requests))
		}
	})
}

func TestVisibleFlushDoesNotLoopWhenResultIsEvictedBeforeRebuild(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		requests := make(chan imgpkg.FetchRequest, 4)
		ready := make(chan tea.Msg, 4)
		available := false
		f := &attachmentTestFetcher{
			fetch: func(req imgpkg.FetchRequest) (imgpkg.FetchResult, error) {
				requests <- req
				available = true
				return imgpkg.FetchResult{}, nil
			},
			prerender: func(_ string, _ image.Point, _ imgpkg.Protocol) (imgpkg.Render, bool) {
				return imgpkg.Render{Lines: []string{"prepared"}}, available
			},
		}
		r := NewRenderer()
		ctx := attachmentContext(f)
		ctx.SendMsg = func(msg tea.Msg) { ready <- msg }
		r.SetContext(ctx)
		flushAttachment(t, r.RenderBlock(squareAttachment, "C1", "1.0", 8, 0, 0, 0).Flushes)
		synctest.Wait()
		if len(ready) != 1 {
			t.Fatalf("got %d ready messages, want 1", len(ready))
		}
		available = false
		flushAttachment(t, r.RenderBlock(squareAttachment, "C1", "1.0", 8, 0, 0, 0).Flushes)
		synctest.Wait()
		if len(requests) != 1 {
			t.Fatalf("ready-triggered rebuild retried an evicted result; got %d fetches, want 1", len(requests))
		}
	})
}

// TestRenderBlock_NonImage_FallsBackToLegacyLine confirms that a
// non-image attachment skips the inline pipeline entirely.
func TestRenderBlock_NonImage_FallsBackToLegacyLine(t *testing.T) {
	styles.Apply("dark", config.Theme{})
	t.Cleanup(func() { styles.Apply("dark", config.Theme{}) })

	r := NewRenderer()
	// No SetContext call — zero-valued context.
	res := r.RenderBlock(Block{Kind: "file", Name: "doc.pdf", URL: "https://example.com/files-pri/T-F/abc123"},
		"C1", "1.0", 80, 0, 0, 0)

	if res.Height != 1 {
		t.Fatalf("expected 1-line fallback, got height %d", res.Height)
	}
	if len(res.Lines) != 1 {
		t.Fatalf("expected 1 fallback line, got %d", len(res.Lines))
	}
	plain := ansi.Strip(res.Lines[0])
	if !strings.Contains(plain, "[File]") {
		t.Fatalf("expected [File] prefix in fallback, got %q", plain)
	}
	if !strings.Contains(plain, "doc.pdf") {
		t.Fatalf("expected filename in fallback, got %q", plain)
	}
}

// TestRenderBlock_ImageWithProtoOff_FallsBack confirms the inline
// path is skipped when the renderer is configured for ProtoOff.
func TestRenderBlock_ImageWithProtoOff_FallsBack(t *testing.T) {
	styles.Apply("dark", config.Theme{})
	t.Cleanup(func() { styles.Apply("dark", config.Theme{}) })

	r := NewRenderer()
	// SetContext explicitly with ProtoOff (no fetcher needed).
	r.SetContext(ImageContext{Protocol: imgpkg.ProtoOff})

	res := r.RenderBlock(Block{
		Kind:   "image",
		FileID: "F123",
		Name:   "x.png",
		URL:    "https://example.com/x.png",
		Thumbs: []ThumbSpec{{URL: "https://example.com/x-720.png", W: 320, H: 240}},
	}, "C1", "1.0", 80, 0, 0, 0)

	if res.Height != 1 {
		t.Fatalf("ProtoOff should fall back to text; got height %d", res.Height)
	}
	if !strings.Contains(res.Lines[0], "[Image]") {
		t.Fatalf("expected [Image] prefix in fallback, got %q", res.Lines[0])
	}
}
