// Package avatar downloads Slack user avatars and renders them at a
// fixed 4×2 cell footprint. Storage delegates to internal/image's
// shared cache; rendering uses kitty graphics on capable terminals
// (sharper), sixel on sixel terminals (SetSixel), and half-block (▀)
// elsewhere. A sixel avatar is encoded once per user; the content panes
// place it like an inline image, and the sixel painter re-sends it only
// when its slot or the text under it changes, not on every redraw.
package avatar

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"net/url"
	"strings"
	"sync"

	"github.com/gammons/slk/internal/debuglog"
	imgpkg "github.com/gammons/slk/internal/image"
	"github.com/gammons/slk/internal/memcache"
)

const (
	// AvatarCols is the width of the rendered avatar in terminal columns.
	AvatarCols = 4
	// AvatarRows is the height in terminal rows. Half-block uses 2 pixel
	// rows per cell row; kitty fits the source image to AvatarCols×AvatarRows
	// cells and the terminal scales pixels appropriately.
	AvatarRows = 2
	// SmallCols×SmallRows is the reply-row avatar (kitty only).
	SmallCols = 2
	SmallRows = 1
)

// avatarPreloadWorkers caps the number of avatar Preload jobs that
// can be downloading + rendering concurrently. Bounding this matters
// because the lazy AvatarFunc path can call Preload for many distinct
// userIDs in a single frame when a scrollback first paints; without
// a bound, each unique user spawned a goroutine that could race to
// write its kitty graphics APC upload to os.Stdout, and a burst of
// hundreds of those is enough to make a kitty terminal visibly stall
// while it decodes them. 8 keeps the disk/network subsystems busy
// without saturating the kitty graphics queue.
const avatarPreloadWorkers = 8

// avatarPreloadQueueSize caps the worker pool's pending-job queue. In
// the lazy-load model this is bounded by visible-history size in
// practice (an extreme channel with thousands of unique authors in a
// scrollback can still be drained linearly). When the queue is full,
// Preload drops the job AND removes the userID from inflight so a
// subsequent retry can re-enqueue. 256 covers ordinary workloads with
// plenty of headroom.
const avatarPreloadQueueSize = 256

// sizedAvatarPx is the CDN variant fetched in place of a Slack original
// avatar (see SizedURL). 72px is ~2x the 4x2-cell slot at a typical
// 9x17 cell, and a few KB where originals run to 3000x3000 and MBs.
const sizedAvatarPx = 72

// Keep rendered variants together under one budget. Decoded pixels belong
// to the shared fetcher, and Kitty upload data belongs to the Kitty renderer.
const avatarRenderBudget = 16 << 20

// Cache wraps an image.Fetcher and memoizes rendered ANSI strings per user.
//
// When the active rendering protocol is kitty, the avatar's "render"
// is a small block of unicode-placeholder cells; the actual image
// upload happens via the kitty side channel (image.KittyOutput) on
// first render of a given user, deduped by the kitty registry's
// per-(key,target) tracking. When the protocol is not kitty (sixel,
// half-block, off, ...), the avatar renders as half-block ANSI text.
type Cache struct {
	fetcher  *imgpkg.Fetcher
	kitty    *imgpkg.KittyRenderer // nil when not using kitty
	useKitty bool
	useSixel bool // also encode a sixel image per avatar; see SetSixel

	mu      sync.Mutex
	renders *memcache.Cache[string, *avatarRender]

	// URL identity survives render eviction and invalidation. The first
	// Preload sets it; only Refresh and PreloadSync can replace it.
	url map[string]string

	// Don't retry a failed fetch on every redraw. Refresh and Invalidate
	// allow a new attempt.
	failed map[string]struct{}

	// A theme switch bumps the encode background version. It starts a new
	// generation, just like terminal cell size invalidation.
	bgVersion uint64

	// Only queued/running jobs hold a slot. The job pointer is its token:
	// Refresh and Invalidate revoke it without disturbing a replacement.
	inflight sync.Map // userID -> *preloadJob; changed under mu

	// onReady notifies the host after a worker stores a render. May be nil.
	onReady func(userID string)

	// preloadCh feeds the bounded worker pool. Preload enqueues jobs
	// here; workers drain. The cache lives for the program's lifetime.
	preloadCh chan *preloadJob

	// sizeURL maps the URL handed to Preload to the URL actually
	// fetched: SizedURL in production. Tests replace it so httptest
	// URLs can stand in for Slack's. nil fetches the URL as given.
	sizeURL func(string) string
}

// An avatarRender is immutable once published. fetchKey identifies the
// actual cached source (sized variant or original), not the Kitty placement.
type avatarRender struct {
	full, small string
	shown       string
	fetchKey    string
	sixel       sixelAvatar
}

func (r *avatarRender) cost() int64 {
	// Account for the buffers, keys, and cache bookkeeping per entry.
	return int64(256 + len(r.full) + len(r.small) + len(r.shown) +
		len(r.fetchKey) + len(r.sixel.key) + cap(r.sixel.bytes))
}

// sixelAvatar is one user's avatar encoded as sixel at the avatar's
// cell footprint, with its placement identity: the user and a hash of
// the bytes, so a changed avatar is a different image to the painter.
type sixelAvatar struct {
	key   string
	bytes []byte
}

type preloadJob struct {
	userID    string
	avatarURL string
	fetchKey  string // optional hint from the render whose source was evicted
	small     bool   // guarded by Cache.mu
}

// NewCache creates an avatar cache backed by the shared image.Fetcher.
// kitty may be nil; in that case (or when useKitty is false) the cache
// renders avatars via half-block regardless of any kitty support
// elsewhere in the app.
func NewCache(fetcher *imgpkg.Fetcher, kitty *imgpkg.KittyRenderer, useKitty bool) *Cache {
	return newCacheForTest(fetcher, kitty, useKitty, avatarPreloadWorkers, avatarPreloadQueueSize)
}

// newCacheForTest is the underlying constructor; production code uses
// NewCache, tests use this to dial worker count and queue size to
// produce deterministic backpressure behavior.
func newCacheForTest(fetcher *imgpkg.Fetcher, kitty *imgpkg.KittyRenderer, useKitty bool, workers, queueSize int) *Cache {
	c := &Cache{
		fetcher:   fetcher,
		kitty:     kitty,
		useKitty:  useKitty && kitty != nil,
		renders:   memcache.New[string, *avatarRender](avatarRenderBudget),
		url:       make(map[string]string),
		failed:    make(map[string]struct{}),
		bgVersion: imgpkg.EncodeBackgroundVersion(),
		preloadCh: make(chan *preloadJob, queueSize),
		sizeURL:   func(u string) string { return SizedURL(u, sizedAvatarPx) },
	}
	for i := 0; i < workers; i++ {
		go c.preloadWorker()
	}
	return c
}

func (c *Cache) preloadWorker() {
	for job := range c.preloadCh {
		c.preloadInner(job)
	}
}

// SetSixel makes the cache encode every avatar as sixel too, for a
// terminal that draws sixel: GetSixel then returns it, beside the
// half-block render Get keeps returning as its fallback. Ignored with
// kitty, which draws avatars itself. Call once at startup, before any
// Preload.
func (c *Cache) SetSixel(on bool) {
	c.useSixel = on && !c.useKitty
}

// SetOnReady registers a callback invoked once per userID after a
// successful Preload completes. Not called for fetch failures. Safe to
// call once at startup before any Preload; concurrent reassignment is
// not supported.
func (c *Cache) SetOnReady(fn func(userID string)) {
	c.onReady = fn
}

// syncEncodeBackgroundLocked drops renders encoded against an older theme.
func (c *Cache) syncEncodeBackgroundLocked() {
	if v := imgpkg.EncodeBackgroundVersion(); c.bgVersion != v {
		c.invalidateLocked(v)
	}
}

// Invalidate starts a new generation of renders after a cell size change.
// Old jobs lose their slots and cannot publish into the new generation.
func (c *Cache) Invalidate() {
	c.mu.Lock()
	c.invalidateLocked(imgpkg.EncodeBackgroundVersion())
	c.mu.Unlock()
}

func (c *Cache) invalidateLocked(bgVersion uint64) {
	c.bgVersion = bgVersion
	if c.renders != nil {
		c.renders.Clear()
	}
	c.inflight.Clear()
	clear(c.failed)
}

// Preload enqueues a download and render unless work is already queued,
// the current render is cached, or fetching failed for the current URL.
// The first URL wins until Refresh or PreloadSync replaces it.
func (c *Cache) Preload(userID, avatarURL string) {
	if avatarURL == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.syncEncodeBackgroundLocked()
	if cur := c.url[userID]; cur != "" {
		avatarURL = cur
	} else {
		c.url[userID] = avatarURL
	}
	if r, ok := c.renders.Get(userID); !ok || r.shown != avatarURL {
		c.enqueueLocked(userID, avatarURL, nil)
	}
}

// enqueueLocked does not wait for queue space. A dropped job leaves its
// slot vacant so a later lookup can retry it.
func (c *Cache) enqueueLocked(userID, avatarURL string, small *avatarRender) {
	if _, failed := c.failed[userID]; failed {
		return
	}
	if current, busy := c.inflight.Load(userID); busy {
		if small != nil {
			current.(*preloadJob).small = true
		}
		return
	}
	job := &preloadJob{userID: userID, avatarURL: avatarURL, small: small != nil}
	if small != nil && small.shown == avatarURL {
		job.fetchKey = small.fetchKey
	}
	select {
	case c.preloadCh <- job:
		c.inflight.Store(userID, job)
	default:
	}
}

// Refresh replaces the user's URL. The old render stays until the new
// one lands; if the full queue drops this job, a later lookup retries it.
func (c *Cache) Refresh(userID, avatarURL string) {
	if avatarURL == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.syncEncodeBackgroundLocked()
	c.url[userID] = avatarURL
	delete(c.failed, userID)
	c.inflight.Delete(userID)
	c.enqueueLocked(userID, avatarURL, nil)
}

// URL returns the avatar URL the cache holds for userID, "" for a user
// it was never given one for.
func (c *Cache) URL(userID string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.url[userID]
}

// PreloadSync replaces the user's URL and renders without using the
// worker queue. Callers that want non-blocking dedup should use Preload.
func (c *Cache) PreloadSync(userID, avatarURL string) {
	if avatarURL == "" {
		return
	}
	job := &preloadJob{userID: userID, avatarURL: avatarURL}
	c.mu.Lock()
	c.syncEncodeBackgroundLocked()
	c.url[userID] = avatarURL
	delete(c.failed, userID)
	c.inflight.Store(userID, job)
	c.mu.Unlock()
	c.preloadInner(job)
}

func (c *Cache) preloadInner(job *preloadJob) {
	c.mu.Lock()
	c.syncEncodeBackgroundLocked()
	current := c.ownsJobLocked(job)
	c.mu.Unlock()
	if !current {
		return
	}
	userID, avatarURL := job.userID, job.avatarURL
	// Source size differs by protocol:
	//   - half-block: (AvatarCols, AvatarRows*2) gives the renderer
	//     exactly the pixel grid it samples, matching the original
	//     pre-kitty pipeline byte-for-byte (parity test relies on this).
	//   - kitty: skip the fetcher's downscale (Target = zero point) so
	//     the renderer's own pixel-target resize starts from the highest
	//     available source resolution. With a 32×32 source (Slack's
	//     image_32) and kitty's internal target of ~32×32, this is
	//     effectively identity scaling — sharp pixels.
	//   - sixel: as kitty, since the sixel encoder scales to the cell
	//     size in pixels; the half-block fallback scales down itself.
	target := image.Pt(AvatarCols, AvatarRows*2)
	if c.useKitty || c.useSixel {
		target = image.Point{}
	}
	originalKey := fetchKey(userID, avatarURL)
	fetchURL, key := avatarURL, originalKey
	if job.fetchKey != originalKey && c.sizeURL != nil {
		fetchURL = c.sizeURL(avatarURL)
		if fetchURL != avatarURL {
			key = fetchKey(userID, fetchURL)
		}
	}
	res, err := c.fetch(key, fetchURL, target)
	if err != nil && fetchURL != avatarURL {
		debuglog.ImgFetch("avatar: sized fetch failed user=%s url=%s err=%v; falling back to original",
			userID, fetchURL, err)
		key = originalKey
		res, err = c.fetch(key, avatarURL, target)
	}
	if err != nil {
		debuglog.ImgFetch("avatar: fetch failed user=%s url=%s err=%v", userID, fetchURL, err)
		c.mu.Lock()
		if c.ownsJobLocked(job) {
			c.inflight.Delete(userID)
			c.failed[userID] = struct{}{}
		}
		c.mu.Unlock()
		return
	}
	rendered := &avatarRender{full: c.renderAvatar(originalKey, res.Img), shown: avatarURL}
	if c.useKitty {
		rendered.fetchKey = key
	}
	if c.useSixel {
		rendered.sixel = encodeSixel(userID, res.Img)
		if rendered.sixel.bytes == nil {
			debuglog.ImgFetch("avatar sixel: encode produced no bytes user=%s", userID)
		} else {
			debuglog.ImgFetch("avatar sixel: encoded user=%s bytes=%d", userID, len(rendered.sixel.bytes))
		}
	}
	c.mu.Lock()
	c.syncEncodeBackgroundLocked()
	if !c.ownsJobLocked(job) {
		c.mu.Unlock()
		return
	}
	if job.small {
		// The fetcher may evict or reject this source before the UI reads
		// it. Render the requested small avatar while the worker has it.
		c.mu.Unlock()
		rendered.small = c.renderKitty(originalKey, res.Img, image.Pt(SmallCols, SmallRows))
		c.mu.Lock()
		c.syncEncodeBackgroundLocked()
		if !c.ownsJobLocked(job) {
			c.mu.Unlock()
			return
		}
	}
	c.inflight.Delete(userID)
	if !c.renders.Set(userID, rendered, rendered.cost()) {
		// Keep the half-block fallback if one sixel exceeds the budget.
		rendered.sixel = sixelAvatar{}
		if !c.renders.Set(userID, rendered, rendered.cost()) {
			c.failed[userID] = struct{}{}
			c.mu.Unlock()
			return
		}
	}
	c.mu.Unlock()
	if c.onReady != nil {
		c.onReady(userID)
	}
}

func (c *Cache) ownsJobLocked(job *preloadJob) bool {
	current, ok := c.inflight.Load(job.userID)
	return ok && current == job
}

// fetch downloads one avatar URL, or reads it from the disk cache,
// under that URL's key.
func (c *Cache) fetch(key, url string, target image.Point) (imgpkg.FetchResult, error) {
	return c.fetcher.Fetch(context.Background(), imgpkg.FetchRequest{
		Key:    key,
		URL:    url,
		Target: target,
	})
}

// fetchKey is the disk-cache key for one user's avatar at one URL, and
// its kitty image key (for the URL handed to Preload): kitty never
// re-uploads a key it has placed, so a changed avatar needs a new one.
// The URL hash means a changed avatar (a new URL) is fetched fresh, and the
// older `avatar-<userID>` entries, which held full-size originals, are
// never read again; the image cache's LRU evicts them.
func fetchKey(userID, url string) string {
	sum := sha256.Sum256([]byte(url))
	return avatarKey(userID) + "-" + hex.EncodeToString(sum[:])[:12]
}

// avatarKey is the "avatar-<userID>" prefix of every key an avatar is
// cached under. The ID is path-escaped: a bot author ID carries the
// sender's username after a "/" (core.BotAuthorID), and the disk cache
// uses the key as a file name. Slack user and bot IDs are unchanged.
func avatarKey(userID string) string {
	return "avatar-" + url.PathEscape(userID)
}

// lookup is what every getter reads through. A render older than the
// user's current URL is still returned, and the current URL is queued
// again in case the full queue dropped its Refresh (Preload's inflight
// set makes that a no-op while it runs), whichever of the user's
// renders a pane draws.
func (c *Cache) lookup(userID string) *avatarRender {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.renders == nil {
		return nil
	}
	c.syncEncodeBackgroundLocked()
	rendered, ok := c.renders.Get(userID)
	if ok {
		if want := c.url[userID]; rendered.shown != want {
			c.enqueueLocked(userID, want, nil)
		}
	}
	return rendered
}

// Get returns the rendered avatar string, or empty if not cached.
func (c *Cache) Get(userID string) string {
	if rendered := c.lookup(userID); rendered != nil {
		return rendered.full
	}
	return ""
}

// GetSixel returns userID's avatar as a sixel image and its placement
// key, or ok false when the cache is not in sixel mode (SetSixel) or the
// avatar is not loaded yet. Get returns the same avatar as half-block,
// which a pane draws while the sixel image cannot be (a pane edge cuts
// it).
func (c *Cache) GetSixel(userID string) (key string, bytes []byte, ok bool) {
	if r := c.lookup(userID); r != nil && r.sixel.bytes != nil {
		return r.sixel.key, r.sixel.bytes, true
	}
	return "", nil, false
}

// encodeSixel encodes img as sixel at the avatar's footprint. The zero
// value when the encoder fails; the caller then has only the half-block
// render, which is what a pane draws without a sixel image.
func encodeSixel(userID string, img image.Image) sixelAvatar {
	out := imgpkg.NewSixelRenderer().Render(img, image.Pt(AvatarCols, AvatarRows))
	if out.OnFlush == nil {
		return sixelAvatar{} // the encoder fell back to half-block
	}
	var buf bytes.Buffer
	if err := out.OnFlush(&buf); err != nil || buf.Len() == 0 {
		return sixelAvatar{}
	}
	sum := sha256.Sum256(buf.Bytes())
	return sixelAvatar{key: avatarKey(userID) + "-" + hex.EncodeToString(sum[:8]), bytes: buf.Bytes()}
}

// GetSmall returns the reply-row avatar, rendering it on first use, or
// empty if the avatar is not loaded yet or not on kitty (a 2×1
// half-block avatar is unreadable).
func (c *Cache) GetSmall(userID string) string {
	r := c.lookup(userID)
	if !c.useKitty || r == nil {
		return ""
	}
	if r.small != "" {
		return r.small
	}
	return c.renderSmall(userID, r)
}

// renderSmall uses the exact variant that supplied the full avatar. A
// cold source needs the worker; Cached never opens a file or downloads.
func (c *Cache) renderSmall(userID string, r *avatarRender) string {
	src, ok := c.fetcher.Cached(r.fetchKey, image.Point{})
	if !ok {
		c.mu.Lock()
		if current, _ := c.renders.Get(userID); current == r {
			c.enqueueLocked(userID, c.url[userID], r)
		}
		c.mu.Unlock()
		return ""
	}
	small := c.renderKitty(fetchKey(userID, r.shown), src, image.Pt(SmallCols, SmallRows))
	if small == "" {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.syncEncodeBackgroundLocked()
	if current, _ := c.renders.Get(userID); current != r {
		return ""
	}
	next := *r
	next.small = small
	c.renders.Set(userID, &next, next.cost())
	return small
}

func (c *Cache) renderAvatar(key string, img image.Image) string {
	target := image.Pt(AvatarCols, AvatarRows)
	if c.useKitty {
		return c.renderKitty(key, img, target)
	}
	return joinLines(imgpkg.HalfBlockRenderer{}.Render(img, target).Lines)
}

func (c *Cache) renderKitty(key string, src image.Image, target image.Point) string {
	out := c.kitty.RenderKey(key, src, target)
	if out.OnFlush != nil {
		_ = out.OnFlush(imgpkg.KittyOutput)
	}
	return joinLines(out.Lines)
}

func joinLines(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n")
}
