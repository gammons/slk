package blockkit

import (
	"context"
	"errors"
	"image"
	"io"
	"strings"
	"testing"
	"testing/synctest"

	imgpkg "github.com/gammons/slk/internal/image"
)

// Keep only the rendered variant, as if the decoded-image memo evicted
// this image before the pane could consume its ready message.
type visibleBlockFetcher struct {
	stubImageFetcher
	requests chan imgpkg.FetchRequest
	err      error
	key      string
	target   image.Point
	ready    imgpkg.Render
}

func (f *visibleBlockFetcher) Fetch(_ context.Context, req imgpkg.FetchRequest) (imgpkg.FetchResult, error) {
	f.requests <- req
	if f.err != nil {
		return imgpkg.FetchResult{}, f.err
	}
	f.key, f.target = req.Key, req.CellTarget
	f.ready = imgpkg.RenderImage(imgpkg.ProtoHalfBlock, f.img, req.CellTarget)
	return imgpkg.FetchResult{Img: f.img}, nil
}

func (f *visibleBlockFetcher) Cached(string, image.Point) (image.Image, bool) { return nil, false }

func (f *visibleBlockFetcher) Prerendered(key string, target image.Point, proto imgpkg.Protocol) (imgpkg.Render, bool) {
	if key == f.key && target == f.target && proto == imgpkg.ProtoHalfBlock {
		return f.ready, true
	}
	return imgpkg.Render{}, false
}

func flushBlockImage(t *testing.T, r RenderResult) {
	t.Helper()
	for _, flush := range r.Flushes {
		if err := flush(io.Discard); err != nil {
			t.Fatalf("flush image: %v", err)
		}
	}
}

func TestBlockImagesFetchWhenFlushed(t *testing.T) {
	for _, tc := range []struct {
		name   string
		render func(string, Context) RenderResult
	}{
		{"image block", func(url string, ctx Context) RenderResult {
			return Render([]Block{ImageBlock{URL: url}}, ctx, 80)
		}},
		{"section accessory", func(url string, ctx Context) RenderResult {
			return Render([]Block{SectionBlock{Text: "body", Accessory: ImageAccessory{URL: url}}}, ctx, 80)
		}},
		{"link preview", func(url string, ctx Context) RenderResult {
			return RenderLegacy([]LegacyAttachment{{Blocks: []Block{ImageBlock{URL: url}}}}, ctx, 80)
		}},
		{"legacy image", func(url string, ctx Context) RenderResult {
			return RenderLegacy([]LegacyAttachment{{ImageURL: url}}, ctx, 80)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				url := "https://example.test/" + strings.ReplaceAll(tc.name, " ", "-") + ".png"
				fetcher := &visibleBlockFetcher{stubImageFetcher: stubImageFetcher{img: stubImage()}, requests: make(chan imgpkg.FetchRequest, 4)}
				ready := make(chan any, 4)
				ctx := imageCtx(imgpkg.ProtoHalfBlock)
				ctx.Fetcher, ctx.VisibleImageFetches = fetcher, &ImageFetches{}
				ctx.SendMsg = func(v any) { ready <- v }

				cold := tc.render(url, ctx)
				synctest.Wait()
				if len(fetcher.requests) != 0 {
					t.Fatal("offscreen measurement started a fetch")
				}
				flushBlockImage(t, cold)
				synctest.Wait()
				if len(fetcher.requests) != 1 || len(ready) != 1 {
					t.Fatalf("visible fetches=%d, ready messages=%d; want one each", len(fetcher.requests), len(ready))
				}
				req := <-fetcher.requests
				if req.URL != url || !req.Gated || req.CellTarget == (image.Point{}) {
					t.Fatalf("expected a gated fetch for %s with a cell target, got %+v", url, req)
				}
				warm := tc.render(url, ctx)
				if warm.Height != cold.Height || !strings.Contains(strings.Join(warm.Lines, "\n"), "▀") {
					t.Fatalf("warm image lost prerender or changed height: cold=%d warm=%d lines=%q", cold.Height, warm.Height, warm.Lines)
				}
				flushBlockImage(t, warm)
				synctest.Wait()
				if len(fetcher.requests) != 0 {
					t.Fatal("warm prerender fetched again after decoded image eviction")
				}
			})
		})
	}
}

func TestFailedVisibleBlockImageDoesNotRetryOnRedraw(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"refused", imgpkg.ErrNotAllowed},
		{"network", errors.New("download failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				fetcher := &visibleBlockFetcher{requests: make(chan imgpkg.FetchRequest, 8), err: tc.err}
				ready := make(chan any, 8)
				ctx := imageCtx(imgpkg.ProtoHalfBlock)
				ctx.Fetcher, ctx.VisibleImageFetches = fetcher, &ImageFetches{}
				ctx.SendMsg = func(v any) { ready <- v }
				blocks := []Block{ImageBlock{URL: "https://example.test/" + tc.name + ".png"}}

				cold := Render(blocks, ctx, 80)
				flushBlockImage(t, cold)
				synctest.Wait()
				flushBlockImage(t, cold)
				flushBlockImage(t, Render(blocks, ctx, 80))
				synctest.Wait()
				if len(fetcher.requests) != 1 || len(ready) != 0 {
					t.Fatalf("failed image made %d attempts and sent %d ready messages, want one attempt and no ready message", len(fetcher.requests), len(ready))
				}
			})
		})
	}
}

func TestBlockImageOutsideTimelineStillFetchesOnRender(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fetcher := &visibleBlockFetcher{stubImageFetcher: stubImageFetcher{img: stubImage()}, requests: make(chan imgpkg.FetchRequest, 4)}
		ctx := imageCtx(imgpkg.ProtoHalfBlock)
		ctx.Fetcher = fetcher
		Render([]Block{ImageBlock{URL: "https://example.test/standalone.png"}}, ctx, 80)
		synctest.Wait()
		if len(fetcher.requests) != 1 {
			t.Fatalf("standalone Block Kit render started %d fetches, want one without a timeline flush", len(fetcher.requests))
		}
	})
}

// A decoded image can be read by the pane before Fetch returns.
type publishingBlockFetcher struct {
	stubImageFetcher
	release  <-chan struct{}
	attempts int
}

func (f *publishingBlockFetcher) Fetch(context.Context, imgpkg.FetchRequest) (imgpkg.FetchResult, error) {
	f.attempts++
	f.img = stubImage()
	<-f.release
	return imgpkg.FetchResult{Img: f.img}, nil
}

func (f *publishingBlockFetcher) Cached(string, image.Point) (image.Image, bool) {
	return f.img, f.img != nil
}

func TestVisibleBlockImageConsumedWhilePendingRefetchesAfterEviction(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		f := &publishingBlockFetcher{release: release}
		ctx := imageCtx(imgpkg.ProtoHalfBlock)
		ctx.Fetcher, ctx.VisibleImageFetches = f, &ImageFetches{}
		blocks := []Block{ImageBlock{URL: "https://example.test/pending.png"}}
		flushBlockImage(t, Render(blocks, ctx, 80))
		synctest.Wait()
		warm := Render(blocks, ctx, 80)
		close(release)
		synctest.Wait()
		if !strings.Contains(strings.Join(warm.Lines, "\n"), "▀") {
			t.Fatalf("expected decoded image while fetch was pending, got %q", warm.Lines)
		}
		f.img = nil
		flushBlockImage(t, Render(blocks, ctx, 80))
		synctest.Wait()
		if f.attempts != 2 {
			t.Fatalf("eviction after early draw: got %d fetches, want 2", f.attempts)
		}
	})
}
