package messages

import (
	"context"
	"fmt"
	"image"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/gammons/slk/internal/config"
	imgpkg "github.com/gammons/slk/internal/image"
	"github.com/gammons/slk/internal/ui/imgrender"
	"github.com/gammons/slk/internal/ui/styles"
)

type visibleAttachmentFetcher struct {
	*galleryFetcher
	requests chan imgpkg.FetchRequest
	release  <-chan struct{}
	memo     sync.Map
}

type visibleAttachmentVariant struct {
	key    string
	target image.Point
}

func (f *visibleAttachmentFetcher) Fetch(_ context.Context, req imgpkg.FetchRequest) (imgpkg.FetchResult, error) {
	f.requests <- req
	<-f.release
	rendered := imgpkg.RenderImage(imgpkg.ProtoHalfBlock, f.img, req.CellTarget)
	f.memo.Store(visibleAttachmentVariant{req.Key, req.CellTarget}, rendered)
	return imgpkg.FetchResult{Img: f.img, Mime: "image/png"}, nil
}

func (*visibleAttachmentFetcher) Cached(string, image.Point) (image.Image, bool) {
	return nil, false
}

func (f *visibleAttachmentFetcher) Prerendered(key string, target image.Point, proto imgpkg.Protocol) (imgpkg.Render, bool) {
	if proto != imgpkg.ProtoHalfBlock {
		return imgpkg.Render{}, false
	}
	v, ok := f.memo.Load(visibleAttachmentVariant{key, target})
	if !ok {
		return imgpkg.Render{}, false
	}
	return v.(imgpkg.Render), true
}

func TestViewLoadsOnlyVisibleAttachmentEntries(t *testing.T) {
	styles.Apply("dark", config.Theme{})
	t.Cleanup(func() { styles.Apply("dark", config.Theme{}) })
	synctest.Test(t, func(t *testing.T) {
		const height, width = 12, 80
		requests := make(chan imgpkg.FetchRequest, 8)
		ready := make(chan tea.Msg, 8)
		release := make(chan struct{})
		defer close(release)
		f := &visibleAttachmentFetcher{galleryFetcher: newGalleryFetcher(), requests: requests, release: release}
		ctx := imgrender.ImageContext{
			Protocol: imgpkg.ProtoHalfBlock, Fetcher: f, CellPixels: image.Pt(4, 20), MaxRows: 3,
			SendMsg: func(msg tea.Msg) { ready <- msg },
		}
		makePane := func(channel, fileID string, count int) *Model {
			first := galleryMessage(count, false)
			first.Text = "earliest photo"
			for i := range first.Attachments {
				first.Attachments[i].FileID = fileID
			}
			items := []MessageItem{first}
			for i := 2; i < 30; i++ {
				items = append(items, MessageItem{
					TS: fmt.Sprintf("%d.000", i), UserID: "U2", UserName: "bob",
					Text: "newer message", Timestamp: "10:31 AM",
				})
			}
			m := New(items, channel)
			m.SetImageContext(ctx)
			return m
		}

		active := makePane("active", "Fvisible", 2)
		untouched := makePane("untouched", "Funtouched", 1)
		for _, pane := range []*Model{active, untouched} {
			view := pane.View(height, width)
			if !strings.Contains(view, "newer message") || strings.Contains(view, "earliest photo") || len(pane.LastHitsForTest()) != 0 {
				t.Fatalf("test fixture did not put the first entry entirely above the viewport: %q", ansi.Strip(view))
			}
		}
		synctest.Wait()
		if len(requests) != 0 {
			t.Fatalf("rendering hidden entries started %d loads", len(requests))
		}

		active.ScrollUp(1000)
		pendingView := active.View(height, width)
		if !strings.Contains(pendingView, "earliest photo") || !strings.Contains(ansi.Strip(pendingView), "Loading") {
			t.Fatalf("scrolling up did not expose the loading placeholder: %q", ansi.Strip(pendingView))
		}
		before := active.LastHitsForTest()
		if len(before) != 2 {
			t.Fatalf("expected two clickable placeholders, got %+v", before)
		}
		for i, hit := range before {
			msg, att, key, ok := active.HitTest(hit.RowStart, hit.ColStart)
			if !ok || msg != 0 || att != i || key != "Fvisible" || hit.RowEnd-hit.RowStart != 3 || hit.ColEnd-hit.ColStart != 15 {
				t.Fatalf("wrong placeholder geometry or hit identity: %+v (msg=%d att=%d key=%q hit=%v)", hit, msg, att, key, ok)
			}
		}
		active.View(height, width)
		synctest.Wait()
		if len(requests) != 1 {
			t.Fatalf("visible duplicate attachments started %d loads, want 1", len(requests))
		}
		if req := <-requests; req.Key != "Fvisible-400" || req.CellTarget != image.Pt(15, 3) || req.Target != image.Pt(60, 60) || !req.Gated {
			t.Fatalf("wrong visible thumbnail request: %+v", req)
		}
		release <- struct{}{}
		synctest.Wait()
		if len(ready) != 1 {
			t.Fatalf("got %d completions for one visible entry, want 1", len(ready))
		}
		msg, ok := (<-ready).(imgrender.ImageReadyMsg)
		if !ok || msg.Channel != "active" || msg.TS != "1.000" || msg.Key != "Fvisible-400" {
			t.Fatalf("wrong completion: %+v", msg)
		}
		active.HandleImageReady(msg.Channel, msg.TS, msg.Key)
		untouched.HandleImageReady(msg.Channel, msg.TS, msg.Key)
		complete := active.View(height, width)
		if strings.Contains(ansi.Strip(complete), "Loading") || !strings.Contains(complete, "▀") {
			t.Fatalf("visible placeholder did not become an image: %q", ansi.Strip(complete))
		}
		if after := active.LastHitsForTest(); !slices.Equal(before, after) {
			t.Fatalf("image completion moved its hit boxes: before=%+v after=%+v", before, after)
		}
		untouched.View(height, width)
		synctest.Wait()
		if len(requests) != 0 {
			t.Fatalf("completion triggered %d extra loads", len(requests))
		}
	})
}
