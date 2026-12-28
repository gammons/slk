package avatar

import (
	"testing"
)

// Invalidate drops every rendered avatar so the lazy Preload path
// re-encodes them, exactly as it would for a user's first render. It is
// how a cell-size change re-points the renders that were encoded at the
// old pixel size.
func TestInvalidate_ClearsRendersAndReleasesInflight(t *testing.T) {
	srv := refreshServer(t)
	url := srv.URL + "/old.png"
	c := newCacheForTest(refreshFetcher(t), nil, false, 0, 1)
	c.SetSixel(true)
	c.PreloadSync("U1", url)

	if _, b, ok := c.GetSixel("U1"); !ok || len(b) == 0 {
		t.Fatal("expected a sixel avatar before Invalidate")
	}
	if c.Get("U1") == "" {
		t.Fatal("expected a half-block render before Invalidate")
	}

	c.Preload("U2", url) // holds its inflight slot while the worker is paused

	c.Invalidate()

	if _, _, ok := c.GetSixel("U1"); ok {
		t.Error("GetSixel answered after Invalidate")
	}
	if got := c.Get("U1"); got != "" {
		t.Errorf("Get(U1) = %q after Invalidate, want empty", got)
	}
	runQueuedAvatar(t, c) // job was queued before Invalidate and must do no work
	if got := c.Get("U2"); got != "" {
		t.Errorf("pending job restored a render after Invalidate: %q", got)
	}
	c.Preload("U2", url)
	runQueuedAvatar(t, c)
	if got := c.Get("U2"); got == "" {
		t.Error("avatar did not reload after Invalidate")
	}
}

// A preload that started before an Invalidate drops its result instead
// of re-storing a render that was encoded at the old pixel size.
func TestPreloadInner_DropsResultAfterInvalidate(t *testing.T) {
	srv := refreshServer(t)
	url := srv.URL + "/old.png"
	c := newCacheForTest(refreshFetcher(t), nil, false, 0, 2)
	c.SetSixel(true)

	started := make(chan struct{})
	release := make(chan struct{})
	workerDone := make(chan struct{})
	c.sizeURL = func(u string) string {
		select {
		case <-started:
		default:
			close(started)
			<-release
		}
		return u
	}

	go func() {
		defer close(workerDone)
		c.PreloadSync("U1", url)
	}()
	<-started
	c.Invalidate()
	c.Preload("U1", url) // replacement generation, queued behind the paused pool
	close(release)
	<-workerDone

	if got := c.Get("U1"); got != "" {
		t.Errorf("Get(U1) = %q, want the mid-flight preload dropped", got)
	}
	if _, _, ok := c.GetSixel("U1"); ok {
		t.Error("GetSixel answered for the mid-flight preload")
	}
	c.Preload("U1", url) // the stale job must not have released the replacement's slot
	runQueuedAvatar(t, c)
	if _, _, ok := c.GetSixel("U1"); !ok {
		t.Error("replacement generation did not render the avatar")
	}
}

// Without an intervening Invalidate, the same preload stores normally --
// the drop is the generation change, not the sizeURL hook.
func TestPreloadInner_StoresWithoutInvalidate(t *testing.T) {
	c, url, done := testCache(t)
	defer done()
	c.SetSixel(true)

	started := make(chan struct{})
	release := make(chan struct{})
	workerDone := make(chan struct{})
	c.sizeURL = func(u string) string {
		close(started)
		<-release
		return u
	}

	go func() {
		defer close(workerDone)
		c.PreloadSync("U1", url)
	}()
	<-started
	close(release)
	<-workerDone

	if got := c.Get("U1"); got == "" {
		t.Error("Get(U1) empty, want the half-block render")
	}
	if _, _, ok := c.GetSixel("U1"); !ok {
		t.Error("GetSixel did not answer")
	}
}
