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
