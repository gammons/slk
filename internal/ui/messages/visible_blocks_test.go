package messages

import (
	"context"
	"fmt"
	"image"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/gammons/slk/internal/core/blocks"
	imgpkg "github.com/gammons/slk/internal/image"
	"github.com/gammons/slk/internal/ui/imgrender"
	"github.com/gammons/slk/internal/ui/messages/blockkit"
)

type countingBlockFetcher struct {
	*imgpkg.Fetcher
	attempts chan imgpkg.FetchRequest
}

func (f *countingBlockFetcher) Fetch(ctx context.Context, req imgpkg.FetchRequest) (imgpkg.FetchResult, error) {
	f.attempts <- req
	return f.Fetcher.Fetch(ctx, req)
}

func TestVisibleBlocksRefreshEveryMessageSharingAnImage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const url = "https://example.test/visible-shared-block.png"
		const height, width = 10, 80
		const imageWidth, imageHeight = 160, 80
		imageMessages := []int{0, 10, 20}
		cache, err := imgpkg.NewCache(t.TempDir(), 10)
		if err != nil {
			t.Fatal(err)
		}
		fetcher := &countingBlockFetcher{imgpkg.NewFetcher(cache, nil), make(chan imgpkg.FetchRequest, 32)}
		png := makeTestPNG(imageWidth, imageHeight)
		gate := make(chan struct{})
		release := sync.OnceFunc(func() { close(gate) })
		defer release()
		fetcher.SetDownloader(func(_ context.Context, _ string) ([]byte, string, error) {
			<-gate
			return png, "image/png", nil
		})

		items := make([]MessageItem, 31)
		for i := range items {
			items[i] = MessageItem{TS: fmt.Sprintf("17000000%02d.000001", i), UserID: "U1", UserName: "alice", Text: "ordinary message"}
		}
		// With 8x16 cells and four image rows, a 2:1 source reserves
		// 16 columns. A square source would omit the loading label.
		for _, i := range imageMessages {
			items[i].Blocks = []blocks.Block{blocks.ImageBlock{
				URL: url, Title: fmt.Sprintf("shared image %d", i), Width: imageWidth, Height: imageHeight,
			}}
		}
		pane := New(items, "general")
		events := make(chan tea.Msg, 32)
		pane.SetImageContext(imgrender.ImageContext{
			Protocol: imgpkg.ProtoHalfBlock, Fetcher: fetcher, CellPixels: image.Pt(8, 16), MaxRows: 4,
			SendMsg: func(msg tea.Msg) { events <- msg },
		})

		view := ansi.Strip(pane.ViewBare(height, width))
		synctest.Wait()
		if !strings.Contains(view, "ordinary message") || strings.Contains(view, "shared image") ||
			strings.Contains(view, "loading…") || len(fetcher.attempts) != 0 {
			t.Fatalf("initial viewport measured offscreen images but should not fetch them: attempts=%d view=%q", len(fetcher.attempts), view)
		}
		show := func(i int) string {
			t.Helper()
			if !pane.SelectByTS(items[i].TS) {
				t.Fatalf("cannot select message %d", i)
			}
			view := ansi.Strip(pane.ViewBare(height, width))
			if !strings.Contains(view, fmt.Sprintf("shared image %d", i)) {
				t.Fatalf("message %d not in viewport: %q", i, view)
			}
			for _, other := range imageMessages {
				if other != i && strings.Contains(view, fmt.Sprintf("shared image %d", other)) {
					t.Fatalf("message %d should be offscreen when showing %d: %q", other, i, view)
				}
			}
			return view
		}
		for _, i := range []int{20, 10, 20} {
			if view := show(i); !strings.Contains(view, "⏳ loading…") {
				t.Fatalf("message %d did not reserve a loading placeholder: %q", i, view)
			}
		}
		synctest.Wait()
		if len(fetcher.attempts) != 1 || len(events) != 0 {
			t.Fatalf("pending shared image: fetch attempts=%d ready events=%d, want one attempt and no ready event", len(fetcher.attempts), len(events))
		}

		applyReady := func(want ...int) {
			t.Helper()
			if len(events) != len(want) {
				t.Fatalf("got %d invalidations, want %d", len(events), len(want))
			}
			seen := make(map[string]bool)
			for range want {
				event := <-events
				ready, ok := event.(blockkit.BlockImageReadyMsg)
				if !ok || ready.URL != url || ready.Channel != "general" {
					t.Fatalf("unexpected image completion: %+v", event)
				}
				seen[ready.TS] = true
				pane.HandleImageReady(ready.Channel, ready.TS, ready.URL)
			}
			for _, i := range want {
				if !seen[items[i].TS] {
					t.Errorf("no invalidation for message %d", i)
				}
			}
		}
		assertWarm := func(i int) {
			t.Helper()
			if view := show(i); strings.Contains(view, "loading…") || !strings.Contains(view, "▀") {
				t.Fatalf("message %d still did not draw the shared image after invalidation: %q", i, view)
			}
		}

		release()
		synctest.Wait()
		applyReady(20, 10)
		assertWarm(20)
		assertWarm(10)

		// Message 0 was measured cold but wasn't visible when the image
		// finished. Its first visible flush should refresh it from the
		// warm cache, not leave the old placeholder or restart the fetch.
		show(0)
		synctest.Wait()
		applyReady(0)
		assertWarm(0)
		if len(fetcher.attempts) != 1 {
			t.Fatalf("ready shared URL fetched again: %d attempts", len(fetcher.attempts))
		}
	})
}

func TestVisibleBlocksEvictedBeforeDraw(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const url = "https://example.test/evicted-block.png"
		items := []MessageItem{{
			TS: "1.000001", UserID: "U1", UserName: "alice",
			Blocks: []blocks.Block{blocks.ImageBlock{URL: url, Width: 160, Height: 80}},
		}}
		release := make(chan struct{})
		close(release)
		f := &visibleAttachmentFetcher{
			galleryFetcher: newGalleryFetcher(), requests: make(chan imgpkg.FetchRequest, 8), release: release,
		}
		events := make(chan tea.Msg, 8)
		pane := New(items, "general")
		pane.SetImageContext(imgrender.ImageContext{
			Protocol: imgpkg.ProtoHalfBlock, Fetcher: f, CellPixels: image.Pt(8, 16), MaxRows: 4,
			SendMsg: func(msg tea.Msg) { events <- msg },
		})
		pane.ViewBare(10, 80)
		synctest.Wait()
		if len(f.requests) != 1 || len(events) != 1 {
			t.Fatalf("initial fetches=%d ready=%d, want one each", len(f.requests), len(events))
		}
		req := <-f.requests
		ready := (<-events).(blockkit.BlockImageReadyMsg)
		variant := visibleAttachmentVariant{req.Key, req.CellTarget}
		rendered, ok := f.memo.LoadAndDelete(variant)
		if !ok {
			t.Fatal("missing prerender to evict")
		}
		redraw := func() string {
			pane.HandleImageReady(ready.Channel, ready.TS, ready.URL)
			view := pane.ViewBare(10, 80)
			synctest.Wait()
			return view
		}
		for range 2 {
			if view := redraw(); !strings.Contains(ansi.Strip(view), "loading…") || len(f.requests) != 0 || len(events) != 0 {
				t.Fatalf("evicted before draw: fetches=%d ready=%d view=%q", len(f.requests), len(events), view)
			}
		}

		// Another pane warms the same image. Once drawn, a later eviction
		// must allow a fresh load, not leave the placeholder stuck.
		f.memo.Store(variant, rendered)
		if view := redraw(); !strings.Contains(view, "▀") {
			t.Fatalf("image did not recover: %q", view)
		}
		f.memo.Delete(variant)
		redraw()
		if len(f.requests) != 1 || len(events) != 1 {
			t.Fatalf("evicted after draw: fetches=%d ready=%d, want one each", len(f.requests), len(events))
		}

		f.memo.Delete(variant)
		pane.SetChannelID("C2")
		pane.SetMessages(items)
		pane.ViewBare(10, 80)
		synctest.Wait()
		if len(f.requests) != 2 || len(events) != 2 {
			t.Fatalf("new channel inherited suppression: fetches=%d ready=%d, want two each", len(f.requests), len(events))
		}
	})
}
