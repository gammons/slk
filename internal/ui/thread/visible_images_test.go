package thread

import (
	"context"
	"image"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	imgpkg "github.com/gammons/slk/internal/image"
	"github.com/gammons/slk/internal/ui/imgrender"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/messages/blockkit"
)

// Only the fetch back end is replaced. Hold each worker in flight until the
// test has redrawn, then publish a cached image and let delivery complete.
type threadFetchProbe struct {
	gate <-chan struct{}
	img  image.Image
	mu   sync.Mutex
	warm map[string]bool
	urls []string
}

func (f *threadFetchProbe) Fetch(_ context.Context, req imgpkg.FetchRequest) (imgpkg.FetchResult, error) {
	f.mu.Lock()
	f.urls = append(f.urls, req.URL)
	f.mu.Unlock()
	<-f.gate
	f.mu.Lock()
	f.warm[req.Key] = true
	f.mu.Unlock()
	return imgpkg.FetchResult{Img: f.img}, nil
}

func (f *threadFetchProbe) Cached(key string, _ image.Point) (image.Image, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.warm[key] {
		return f.img, true
	}
	return nil, false
}

func (*threadFetchProbe) Prerendered(string, image.Point, imgpkg.Protocol) (imgpkg.Render, bool) {
	return imgpkg.Render{}, false
}

func (*threadFetchProbe) ConfigurePrerender(imgpkg.Protocol)            {}
func (*threadFetchProbe) ConfigurePrerenderKitty(*imgpkg.KittyRenderer) {}
func (*threadFetchProbe) InvalidatePrerender()                          {}

func (f *threadFetchProbe) wantRequests(t *testing.T, want ...string) {
	t.Helper()
	synctest.Wait()
	f.mu.Lock()
	got := f.urls
	f.urls = nil
	f.mu.Unlock()
	if !slices.Equal(got, want) {
		t.Fatalf("fetch URLs = %v, want %v", got, want)
	}
}

func threadWithFetchProbe(proto imgpkg.Protocol) (*Model, *threadFetchProbe, func()) {
	gate := make(chan struct{})
	f := &threadFetchProbe{gate: gate, img: image.NewRGBA(image.Rect(0, 0, 8, 8)), warm: map[string]bool{}}
	m := New()
	m.SetImageContext(imgrender.ImageContext{
		Protocol: proto, Fetcher: f, CellPixels: image.Pt(8, 16), MaxRows: 4,
		SendMsg: func(tea.Msg) {},
	})
	return m, f, sync.OnceFunc(func() { close(gate) })
}

func threadImageParent(url string) messages.MessageItem {
	return messages.MessageItem{
		TS: "1700000001.000000", UserName: "alice", Text: "parent",
		Attachments: []messages.Attachment{{
			Kind: "image", Name: "parent.png", FileID: "F-PARENT", URL: url,
			Thumbs: []messages.ThumbSpec{{URL: url, W: 64, H: 64}},
		}},
	}
}

func TestThreadFetchesOnlyVisibleEntriesOnScroll(t *testing.T) {
	for _, proto := range []imgpkg.Protocol{imgpkg.ProtoHalfBlock, imgpkg.ProtoSixel, imgpkg.ProtoKitty} {
		t.Run(proto.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, f, complete := threadWithFetchProbe(proto)
				defer complete()
				const width, height = 60, 3 // one row below the breadcrumb
				parentURL := "https://example.test/" + proto.String() + "/parent.png"
				replyURL := "https://example.test/" + proto.String() + "/reply.png"
				parent := threadImageParent(parentURL)
				reply := messages.MessageItem{
					TS: "1700000002.000000", UserName: "bob",
					Blocks: []blockkit.Block{blockkit.ImageBlock{URL: replyURL, Width: 64, Height: 64}},
				}
				last := messages.MessageItem{TS: "1700000003.000000", UserName: "carol", Text: "newest reply"}
				m.SetThread(parent, []messages.MessageItem{reply, last}, "C1", parent.TS)
				m.SetLastReadTS(parent.TS)
				_ = m.View(height, width)
				f.wantRequests(t)

				// The unread landmark is visible, but neither message beside it is.
				replyStart := replyOffset(m, 0)
				m.ScrollUp(m.list.YOffset() - replyStart + 1)
				if frame := m.View(height, width); !strings.Contains(frame, "new") {
					t.Fatalf("scroll did not expose the unread landmark: %q", frame)
				}
				f.wantRequests(t)

				m.ScrollDown(1)
				_ = m.ViewBare(height, width)
				f.wantRequests(t, replyURL)
				_ = m.ViewBare(height, width)
				f.wantRequests(t)

				// The parent entry's last row is a rule, not part of the message.
				parentRule := len(m.list.Entries()[0].Lines) - 1
				m.ScrollUp(m.list.YOffset() - parentRule)
				_ = m.View(height, width)
				f.wantRequests(t)

				m.ScrollUp(m.list.YOffset())
				_ = m.View(height, width)
				f.wantRequests(t, parentURL)
				_ = m.View(height, width)
				f.wantRequests(t)
				if selected := m.SelectedReply(); selected == nil || selected.TS != last.TS {
					t.Fatalf("scroll moved selection from the newest reply: %+v", selected)
				}
			})
		})
	}
}

func TestReplylessThreadRefetchesVisibleImageAfterEviction(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, f, complete := threadWithFetchProbe(imgpkg.ProtoHalfBlock)
		defer complete()
		const url = "https://example.test/refetch/parent.png"
		parent := threadImageParent(url)
		m.SetThread(parent, nil, "C1", parent.TS)
		_ = m.View(2, 60) // breadcrumb only; even the first parent row is clipped
		f.wantRequests(t)
		_ = m.View(8, 60)
		f.wantRequests(t, url)
		complete()
		f.wantRequests(t)

		// A warm paint consumes the completed fetch before eviction.
		m.InvalidateCache()
		if frame := m.View(8, 60); !strings.Contains(frame, "▀") {
			t.Fatalf("warm thread frame did not paint the image: %q", frame)
		}
		f.wantRequests(t)

		f.mu.Lock()
		clear(f.warm)
		f.mu.Unlock()
		m.InvalidateCache()
		if frame := m.View(8, 60); strings.Contains(frame, "▀") {
			t.Fatalf("thread frame still painted the evicted image: %q", frame)
		}
		f.wantRequests(t, url)
	})
}

func TestReplylessThreadDoesNotRefetchAfterEvictionBeforeWarmPaint(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, f, complete := threadWithFetchProbe(imgpkg.ProtoHalfBlock)
		defer complete()
		const url = "https://example.test/unconsumed/parent.png"
		parent := threadImageParent(url)
		m.SetThread(parent, nil, "C1", parent.TS)
		_ = m.View(8, 60)
		f.wantRequests(t, url)
		complete()
		f.wantRequests(t)

		// If the image disappears before its first warm paint, rebuilding
		// the visible placeholder must not start a fetch/redraw loop.
		f.mu.Lock()
		clear(f.warm)
		f.mu.Unlock()
		for range 2 {
			m.InvalidateCache()
			_ = m.View(8, 60)
			f.wantRequests(t)
		}
	})
}
