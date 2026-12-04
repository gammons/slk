package avatar

import (
	"bytes"
	"image"
	imgcolor "image/color"
	imgpng "image/png"
	"net/http"
	"net/http/httptest"
	"testing"

	imgpkg "github.com/gammons/slk/internal/image"
)

// refreshServer serves a red /old.png and a blue /new.png, so the two
// avatars render differently, and a /block.png that waits for release
// after announcing itself on serving.
func refreshServer(t *testing.T, serving chan<- struct{}, release <-chan struct{}) *httptest.Server {
	t.Helper()
	encode := func(c imgcolor.RGBA) []byte {
		img := image.NewRGBA(image.Rect(0, 0, 16, 16))
		for y := 0; y < 16; y++ {
			for x := 0; x < 16; x++ {
				img.Set(x, y, c)
			}
		}
		var buf bytes.Buffer
		if err := imgpng.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	red, blue := encode(imgcolor.RGBA{255, 0, 0, 255}), encode(imgcolor.RGBA{0, 0, 255, 255})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := red
		switch r.URL.Path {
		case "/new.png":
			body = blue
		case "/block.png":
			serving <- struct{}{}
			<-release
		}
		w.Header().Set("Content-Type", "image/png")
		w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func refreshFetcher(t *testing.T) *imgpkg.Fetcher {
	t.Helper()
	ic, err := imgpkg.NewCache(t.TempDir(), 10)
	if err != nil {
		t.Fatal(err)
	}
	return imgpkg.NewFetcher(ic, http.DefaultClient)
}

// Kitty never re-uploads a key it has placed, so a refreshed avatar
// needs a new image key: otherwise the old picture stays on screen.
func TestRefresh_KittyUploadsChangedAvatar(t *testing.T) {
	t.Setenv("TMUX", "")
	srv := refreshServer(t, nil, nil)
	saved := imgpkg.KittyOutput
	defer func() { imgpkg.KittyOutput = saved }()
	var sideCh bytes.Buffer
	imgpkg.KittyOutput = &sideCh

	c := NewCache(refreshFetcher(t), imgpkg.NewKittyRenderer(imgpkg.NewRegistry()), true)
	ready := make(chan string, 1)
	c.SetOnReady(func(id string) { ready <- id })
	c.PreloadSync("U1", srv.URL+"/old.png")
	<-ready
	oldRender, oldSmall := c.Get("U1"), c.GetSmall("U1")
	uploaded := sideCh.Len()

	c.Refresh("U1", srv.URL+"/new.png")
	<-ready

	if sideCh.Len() == uploaded {
		t.Fatal("refreshed avatar was not uploaded to kitty")
	}
	if c.Get("U1") == oldRender {
		t.Error("refreshed avatar still places the old kitty image")
	}
	if c.GetSmall("U1") == oldSmall {
		t.Error("refreshed reply-row avatar still places the old kitty image")
	}
}

// A load of the old URL that finishes after the refresh landed must not
// replace the newer picture.
func TestRefresh_StaleLoadFinishingLastIsDropped(t *testing.T) {
	srv := refreshServer(t, nil, nil)
	c := NewCache(refreshFetcher(t), nil, false)
	oldURL, newURL := srv.URL+"/old.png", srv.URL+"/new.png"

	started := make(chan struct{})
	release := make(chan struct{})
	c.sizeURL = func(u string) string {
		if u == oldURL {
			close(started)
			<-release
		}
		return u
	}
	oldDone := make(chan struct{})
	go func() {
		defer close(oldDone)
		c.PreloadSync("U1", oldURL)
	}()
	<-started
	c.PreloadSync("U1", newURL)
	newRender := c.Get("U1")
	if newRender == "" {
		t.Fatal("precondition: the new avatar did not render")
	}
	close(release)
	<-oldDone

	if got := c.Get("U1"); got != newRender {
		t.Error("the old avatar's late load replaced the new one")
	}
}

// A refresh the full queue dropped is retried on a later render, while
// the old picture keeps showing, whichever getter draws the user: a
// user seen only in reply rows (GetSmall) or as sixel retries too.
func TestRefresh_DroppedByFullQueueIsRetried(t *testing.T) {
	for name, get := range map[string]func(*Cache, string){
		"Get":      func(c *Cache, id string) { c.Get(id) },
		"GetSmall": func(c *Cache, id string) { c.GetSmall(id) },
		"GetSixel": func(c *Cache, id string) { c.GetSixel(id) },
	} {
		t.Run(name, func(t *testing.T) {
			serving := make(chan struct{}, 4)
			release := make(chan struct{})
			srv := refreshServer(t, serving, release)
			c := newCacheForTest(refreshFetcher(t), nil, false, 1, 1)
			ready := make(chan string, 8)
			c.SetOnReady(func(id string) { ready <- id })

			c.PreloadSync("U1", srv.URL+"/old.png")
			<-ready
			oldRender := c.Get("U1")

			c.Preload("U_W", srv.URL+"/block.png") // the lone worker
			<-serving
			c.Preload("U_Q", srv.URL+"/block.png") // fills the 1-slot queue
			c.Refresh("U1", srv.URL+"/new.png")
			if _, queued := c.inflight.Load("U1"); queued {
				close(release)
				t.Fatal("precondition: the refresh was not dropped by the full queue")
			}
			if got := c.Get("U1"); got != oldRender {
				close(release)
				t.Fatal("the old avatar stopped showing while its refresh was pending")
			}
			close(release)
			for range 2 {
				<-ready // U_W, U_Q
			}

			get(c, "U1")
			if _, queued := c.inflight.Load("U1"); !queued {
				t.Fatalf("%s did not queue the dropped refresh again", name)
			}
			if id := <-ready; id != "U1" {
				t.Fatalf("onReady(%q), want U1", id)
			}
			if got := c.Get("U1"); got == oldRender {
				t.Error("the retried refresh did not replace the old avatar")
			}
		})
	}
}
