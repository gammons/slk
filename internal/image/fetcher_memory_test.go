package image

import (
	"context"
	"errors"
	"image"
	"image/color"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/gammons/slk/internal/memcache"
)

func testMemoryFetcher(t *testing.T) *Fetcher {
	t.Helper()
	cache, err := NewCache(t.TempDir(), 10)
	if err != nil {
		t.Fatal(err)
	}
	return NewFetcher(cache, nil)
}

func TestFetcher_MemoryEvictionReloadsFromDisk(t *testing.T) {
	f := testMemoryFetcher(t)
	f.ConfigurePrerender(ProtoHalfBlock)
	f.decoded = memcache.New[string, image.Image](imageBytes(image.NewRGBA(image.Rect(0, 0, 4, 4))))
	cells := image.Pt(2, 1)
	render := RenderImage(ProtoHalfBlock, image.NewGray(image.Rect(0, 0, 4, 4)), cells)
	// Use one entry's cost; ANSI line lengths can vary with colour.
	f.prerendered = memcache.New[string, Render](renderBytes(render))
	body := tinyPNG(t, 8, 8, color.RGBA{A: 255})
	downloads := 0
	f.SetDownloader(func(context.Context, string) ([]byte, string, error) {
		downloads++
		return body, "image/png", nil
	})

	req := FetchRequest{Key: "one", Target: image.Pt(4, 4), CellTarget: cells}
	first, err := f.Fetch(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := f.Prerendered(req.Key, cells, ProtoHalfBlock); !ok {
		t.Fatal("first fetch did not prerender")
	}
	other := req
	other.Key = "two"
	if _, err := f.Fetch(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.Cached(req.Key, req.Target); ok {
		t.Fatal("decoded image did not evict")
	}
	if _, ok := f.Prerendered(req.Key, cells, ProtoHalfBlock); ok {
		t.Fatal("prerender did not evict")
	}

	reloaded, err := f.Fetch(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if downloads != 2 || reloaded.Source != first.Source || reloaded.Mime != "image/png" {
		t.Fatalf("evicted image did not reload from disk: downloads=%d, source=%q, mime=%q", downloads, reloaded.Source, reloaded.Mime)
	}
	if img, ok := f.Cached(req.Key, req.Target); !ok || img.Bounds().Size() != req.Target {
		t.Fatalf("reloaded image did not restore decoded memo: %v", img)
	}
	if r, ok := f.Prerendered(req.Key, cells, ProtoHalfBlock); !ok || len(r.Lines) != 1 || !strings.Contains(r.Lines[0], "▀") {
		t.Fatalf("reloaded image did not restore output: %+v", r)
	}
}

func TestFetcher_PrerenderSurvivesRejectedDecodedAdmission(t *testing.T) {
	f := testMemoryFetcher(t)
	f.ConfigurePrerender(ProtoHalfBlock)
	f.decoded = memcache.New[string, image.Image](1)
	body := tinyPNG(t, 8, 8, color.RGBA{R: 200, A: 255})
	f.SetDownloader(func(context.Context, string) ([]byte, string, error) { return body, "image/png", nil })
	req := FetchRequest{Key: "red", Target: image.Pt(4, 4), CellTarget: image.Pt(2, 1)}
	if _, err := f.Fetch(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.Cached(req.Key, req.Target); ok {
		t.Fatal("oversized decoded image should not be memoized")
	}
	if r, ok := f.Prerendered(req.Key, req.CellTarget, ProtoHalfBlock); !ok || len(r.Lines) != 1 || !strings.Contains(r.Lines[0], "\x1b[38;2;200;0;0m") {
		t.Fatalf("no red prerender for rejected decoded image: %+v", r)
	}
}

func TestFetcher_RejectedInlineDoesNotReportReady(t *testing.T) {
	f := testMemoryFetcher(t)
	f.ConfigurePrerender(ProtoHalfBlock)
	f.decoded = memcache.New[string, image.Image](1)
	f.prerendered = memcache.New[string, Render](1)
	body := tinyPNG(t, 8, 8, color.RGBA{B: 200, A: 255})
	f.SetDownloader(func(context.Context, string) ([]byte, string, error) { return body, "image/png", nil })
	req := FetchRequest{Key: "blue", Target: image.Pt(4, 4), CellTarget: image.Pt(2, 1)}
	if _, err := f.Fetch(t.Context(), req); err == nil {
		t.Fatal("unavailable image reported ready; consumers would retry on every rebuild")
	}
	if _, ok := f.Cached(req.Key, req.Target); ok {
		t.Fatal("rejected image left a decoded memo marker")
	}
	if _, ok := f.Prerendered(req.Key, req.CellTarget, ProtoHalfBlock); ok {
		t.Fatal("rejected image left a prerender marker")
	}

	// A preview still needs pixels even when neither memo has room.
	req.CellTarget = image.Point{}
	req.Target = image.Point{}
	r, err := f.Fetch(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if r.Img == nil || r.Img.Bounds().Size() != image.Pt(8, 8) {
		t.Fatalf("preview didn't receive original pixels: %v", r.Img)
	}
}

func TestFetcher_ConcurrentSameKeyDistinctTargets(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := testMemoryFetcher(t)
		f.ConfigurePrerender(ProtoHalfBlock)
		body := tinyPNG(t, 12, 12, color.RGBA{G: 200, A: 255})
		downloadStarted, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		f.SetDownloader(func(context.Context, string) ([]byte, string, error) {
			called := false
			once.Do(func() {
				called = true
				close(downloadStarted)
			})
			if !called {
				return nil, "", errors.New("duplicate raw download")
			}
			<-release
			return body, "image/png", nil
		})

		requests := []FetchRequest{
			{Key: "shared", Target: image.Pt(4, 4), CellTarget: image.Pt(2, 1)},
			{Key: "shared", Target: image.Pt(8, 6), CellTarget: image.Pt(4, 2)},
			{Key: "shared", Target: image.Pt(4, 4), CellTarget: image.Pt(1, 2)},
		}
		var wg sync.WaitGroup
		for i, req := range requests {
			wg.Go(func() {
				r, err := f.Fetch(t.Context(), req)
				if err != nil {
					t.Errorf("fetch %v: %v", req, err)
					return
				}
				if r.Img == nil || r.Img.Bounds().Size() != req.Target {
					t.Errorf("wrong image for %v: %v", req.Target, r.Img)
				}
			})
			if i == 0 {
				<-downloadStarted
			}
		}
		synctest.Wait()
		close(release)
		wg.Wait()
		for _, req := range requests {
			if _, ok := f.Cached(req.Key, req.Target); !ok {
				t.Errorf("missing decoded image for %v", req.Target)
			}
			if r, ok := f.Prerendered(req.Key, req.CellTarget, ProtoHalfBlock); !ok || len(r.Lines) != req.CellTarget.Y {
				t.Errorf("missing prerender for %v", req.CellTarget)
			}
		}
	})
}

func TestFetcher_DiskDecodeWaitsForSlotAndCanCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := testMemoryFetcher(t)
		body := tinyPNG(t, 8, 8, color.RGBA{A: 255})
		if _, err := f.cache.Put("disk", "png", body); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := f.acquireDecode(t.Context()); err != nil {
				t.Fatal(err)
			}
			defer func() { <-f.decodeSem }()
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := f.Fetch(ctx, FetchRequest{Key: "disk", Target: image.Pt(4, 4)})
			done <- err
		}()
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("disk hit bypassed the full decode gate: %v", err)
		default:
		}
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("waiting fetch returned %v, want context.Canceled", err)
		}
		if _, ok := f.Cached("disk", image.Pt(4, 4)); ok {
			t.Fatal("canceled decode left a memo entry")
		}
	})
}

func TestFetcher_ReloadsDiskHitEvictedWaitingForDecode(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := testMemoryFetcher(t)
		want := color.RGBA{R: 12, G: 34, B: 56, A: 255}
		body := tinyPNG(t, 4, 4, want)
		if _, err := f.cache.Put("disk", "png", body); err != nil {
			t.Fatal(err)
		}
		downloads := 0
		f.SetDownloader(func(context.Context, string) ([]byte, string, error) {
			downloads++
			return body, "image/png", nil
		})

		held := 0
		defer func() {
			for range held {
				<-f.decodeSem
			}
		}()
		for range decodeSlots {
			if err := f.acquireDecode(t.Context()); err != nil {
				t.Fatal(err)
			}
			held++
		}

		type fetchOutcome struct {
			res FetchResult
			err error
		}
		req := FetchRequest{Key: "disk", URL: "https://example.test/disk.png", Target: image.Pt(4, 4)}
		done := make(chan fetchOutcome, 1)
		go func() {
			res, err := f.Fetch(t.Context(), req)
			done <- fetchOutcome{res: res, err: err}
		}()

		synctest.Wait()
		select {
		case out := <-done:
			t.Fatalf("disk hit bypassed the full decode gate: %v", out.err)
		default:
		}

		if !f.cache.Delete(req.Key) {
			t.Fatal("disk cache entry was not present to evict")
		}
		for range held {
			<-f.decodeSem
			held--
		}

		out := <-done
		if out.err != nil {
			t.Fatalf("Fetch after disk eviction while waiting for decode failed: %v", out.err)
		}
		if downloads != 1 {
			t.Fatalf("downloads = %d, want 1", downloads)
		}
		if out.res.Img == nil || out.res.Img.Bounds().Size() != req.Target {
			t.Fatalf("unexpected decoded image: %v", out.res.Img)
		}
		if got := color.RGBAModel.Convert(out.res.Img.At(0, 0)); got != want {
			t.Fatalf("decoded pixel (0,0) = %v, want %v", got, want)
		}
	})
}

func TestFetcher_RejectsOverflowingTargetsBeforeDownload(t *testing.T) {
	f := testMemoryFetcher(t)
	f.ConfigurePrerender(ProtoHalfBlock)
	f.SetDownloader(func(context.Context, string) ([]byte, string, error) {
		t.Error("invalid target should not trigger a download")
		return nil, "", errors.New("unexpected download")
	})
	// Their products would wrap if we checked the area using multiplication.
	huge := image.Pt(int(^uint(0)>>1), 2)
	for _, req := range []FetchRequest{{Key: "pixels", Target: huge}, {Key: "cells", CellTarget: huge}} {
		if _, err := f.Fetch(t.Context(), req); err == nil {
			t.Errorf("fetch accepted oversized request %v", req)
		}
	}
}

func TestDownscale_IdentityKeepsOriginalPixels(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	img.SetNRGBA(1, 0, color.NRGBA{R: 173, G: 23, B: 12, A: 95})
	if got := downscale(img, image.Pt(2, 1)); got != img {
		t.Fatal("identity downscale copied the original image")
	}
	if got := img.NRGBAAt(1, 0); got != (color.NRGBA{R: 173, G: 23, B: 12, A: 95}) {
		t.Fatalf("identity downscale changed source pixels: %v", got)
	}
}
