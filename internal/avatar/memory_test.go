package avatar

import (
	"bytes"
	"net/http"
	"strings"
	"testing"

	imgpkg "github.com/gammons/slk/internal/image"
	"github.com/gammons/slk/internal/memcache"
)

func TestAvatarEviction_ReloadsLatestURLWithoutDuplicatingRefresh(t *testing.T) {
	srv := refreshServer(t)
	oldURL, newURL := srv.URL+"/old.png", srv.URL+"/new.png"
	c := newCacheForTest(refreshFetcher(t), nil, false, 0, 4)
	c.SetSixel(true)
	c.PreloadSync("U1", oldURL)
	oldRender := c.Get("U1")
	if _, _, ok := c.GetSixel("U1"); !ok || oldRender == "" {
		t.Fatal("expected both avatar formats before eviction")
	}

	// The fixture's solid red and blue avatars both fit. Leave room for
	// either one, but not both, without assuming encoder byte counts.
	red, _ := c.renders.Get("U1")
	c.PreloadSync("U2", newURL)
	blue, _ := c.renders.Get("U2")
	c.renders = memcache.New[string, *avatarRender](max(red.cost(), blue.cost()))
	c.renders.Set("U1", red, red.cost())

	c.Refresh("U1", newURL)
	c.PreloadSync("U2", oldURL) // evicts the stale render, not the queued refresh
	if got := c.Get("U1"); got != "" {
		t.Errorf("evicted half-block avatar still shows: %q", got)
	}
	if _, _, ok := c.GetSixel("U1"); ok {
		t.Error("evicted sixel avatar still shows")
	}
	c.Preload("U1", oldURL)
	runQueuedAvatar(t, c)
	if got := c.Get("U1"); got == "" || got == oldRender {
		t.Fatalf("eviction lost the pending refresh: %q", got)
	}
	newRender := c.Get("U1")
	newSixelKey, _, ok := c.GetSixel("U1")
	if !ok {
		t.Fatal("refresh did not restore the sixel avatar")
	}

	c.PreloadSync("U2", oldURL)
	if got := c.Get("U1"); got != "" {
		t.Fatalf("refreshed avatar did not evict: %q", got)
	}
	c.Preload("U1", oldURL) // the caller still has the stale URL
	runQueuedAvatar(t, c)
	if got := c.Get("U1"); got != newRender {
		t.Errorf("reload rendered the caller's stale URL: %q", got)
	}
	if key, _, ok := c.GetSixel("U1"); !ok || key != newSixelKey {
		t.Errorf("reload did not restore the refreshed sixel: key=%q ok=%v", key, ok)
	}
}

func TestGetSmall_ReloadsEvictedSourceOnce(t *testing.T) {
	t.Setenv("TMUX", "")
	srv, requests := sizedTestServer(t, []string{"/a_original.png"}, nil)
	disk := newImgCache(t)
	var sideCh bytes.Buffer
	saved := imgpkg.KittyOutput
	t.Cleanup(func() { imgpkg.KittyOutput = saved })
	imgpkg.KittyOutput = &sideCh

	c := newCacheForTest(imgpkg.NewFetcher(disk, http.DefaultClient), imgpkg.NewKittyRenderer(imgpkg.NewRegistry()), true, 0, 4)
	c.sizeURL = testSizeURL
	c.PreloadSync("U1", srv.URL+"/a_original.png")
	full := c.Get("U1")
	c.fetcher = imgpkg.NewFetcher(disk, http.DefaultClient) // cold decoded memo, same disk cache

	for range 3 {
		if got := c.GetSmall("U1"); got != "" {
			t.Fatalf("small avatar showed before its source was reloaded: %q", got)
		}
	}
	if got := c.Get("U1"); got == "" || got != full {
		t.Fatalf("source eviction disrupted the loaded full avatar: %q", got)
	}
	runQueuedAvatar(t, c)
	c.fetcher = imgpkg.NewFetcher(disk, http.DefaultClient) // evicted again before the next redraw
	if got := c.GetSmall("U1"); !strings.ContainsRune(got, '\U0010EEEE') {
		t.Fatalf("small avatar did not recover after the worker ran: %q", got)
	}
	if got := requests.get(); len(got) != 2 || got[0] != "/a_72.png" || got[1] != "/a_original.png" {
		t.Errorf("source reload should use the existing disk entry, requests = %v", got)
	}
}

// Tests use a paused pool to establish the exact jobs scheduled by redraws.
func runQueuedAvatar(t *testing.T, c *Cache) {
	t.Helper()
	select {
	case job := <-c.preloadCh:
		c.preloadInner(job)
	default:
		t.Fatal("expected an avatar job queued for the worker")
	}
	select {
	case job := <-c.preloadCh:
		t.Fatalf("redraw queued a duplicate avatar job for %s", job.userID)
	default:
	}
}
