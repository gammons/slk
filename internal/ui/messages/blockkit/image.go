// Block Kit image rendering for image blocks, section accessories,
// and legacy attachments (including nested link previews).
package blockkit

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"image"
	"io"
	"strings"
	"sync"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/debuglog"
	imgpkg "github.com/gammons/slk/internal/image"
	"github.com/gammons/slk/internal/memcache"
	"github.com/gammons/slk/internal/ui/styles"
)

// urlCacheKey hashes a URL into a short, stable cache key suitable
// for use with the image package's fetcher and renderer. Block image
// URLs lack the file-ID + thumb-suffix structure of the legacy file
// pipeline, so we derive a content-addressable key from the URL
// itself. The "BK-" prefix isolates blockkit-derived keys from
// file-ID keys ("F0123ABCD-720") in the shared cache.
func urlCacheKey(url string) string {
	sum := sha1.Sum([]byte(url))
	return "BK-" + hex.EncodeToString(sum[:8])
}

// fitFallbackLine returns the first of forms that fits availWidth, else
// the last form truncated to it. An availWidth of 0 or less means the
// caller does not know the width, and the first form is returned as is.
//
// Every fallback line here is counted by its caller as exactly one row:
// RenderMessage advances its row cursor by len(bkLines)
// (preAttachmentRows, render_message.go), but the pane re-wraps the
// finished message through a lipgloss width in WrapRows. A line wider
// than the pane therefore becomes two visual rows that nothing counted,
// and every later file image, click target and sixel placement in that
// message is shifted up a row. Fitting the line is what keeps the count
// and the output agreeing.
//
// Truncating rather than wrapping is deliberate: these lines are OSC 8
// hyperlinks, and ScanOsc8Spans only registers a span that starts and
// ends on one row, so a wrapped link would lose its click target. The
// label is cut before the hyperlink is wrapped around it, so the
// closing sequence always survives, and the full URL stays the link's
// target however short the visible label gets.
func fitFallbackLine(availWidth int, forms ...string) string {
	if availWidth <= 0 {
		return forms[0]
	}
	for _, f := range forms {
		if lipgloss.Width(f) <= availWidth {
			return f
		}
	}
	return truncateToWidth(forms[len(forms)-1], availWidth)
}

// renderImageFallback returns a single OSC-8 hyperlinked line for an
// image we cannot render inline (no fetcher, ProtoOff, empty URL, or
// missing cell metrics). Format: "[image] <url>", fitted to availWidth.
func renderImageFallback(url string, availWidth int) string {
	if url == "" {
		return mutedStyle().Render(fitFallbackLine(availWidth, "[image] (no url)", "[image]"))
	}
	label := fitFallbackLine(availWidth, "[image] "+url, "[image]")
	// OSC-8 hyperlink: \x1b]8;;URL\x1b\\LABEL\x1b]8;;\x1b\\
	hyper := "\x1b]8;;" + url + "\x1b\\" + label + "\x1b]8;;\x1b\\"
	return mutedStyle().Render(hyper)
}

// imageFallback is the line drawn for an image fetchOrPlaceholder did not
// draw: "not loaded" when the user may allow it (the I key), else the
// plain link. Both are fitted to availWidth; the shorter forms keep the
// I hint visible in a pane too narrow for the whole sentence, as
// imgrender's renderNotLoadedLine does for a file thumbnail.
func imageFallback(ctx Context, url string, availWidth int) string {
	if url != "" && ctx.Policy.Decide(url) == imgpkg.Ask {
		return mutedStyle().Render(fitFallbackLine(availWidth,
			NotLoadedLabel(imgpkg.HostOf(url)),
			"[not loaded · I]",
			"[I]"))
	}
	return renderImageFallback(url, availWidth)
}

// NotLoadedLabel is the line drawn in place of an image the load policy
// is waiting on the user for.
func NotLoadedLabel(host string) string {
	return "[image from " + host + " not loaded · I to load]"
}

// ImageFetches tracks visible Block Kit requests for one pane and image
// context. Remember failures and undrawn successes so eviction between a
// ready notification and the next frame cannot start a fetch loop. A warm
// render consumes the record; changing channels drops the whole tracker.
type ImageFetches struct {
	mu      sync.Mutex
	pending map[blockImageVariant]*pendingBlockImage
	settled *memcache.Cache[blockImageVariant, struct{}]
}

const blockImageSettledLimit = 256

// Standalone surfaces historically start cold fetches during render.
// Only timeline panes opt into visibility gating and settled tracking.
var eagerImageFetches ImageFetches

type blockImageVariant struct {
	key           string
	cells, pixels image.Point
	protocol      imgpkg.Protocol
}

type imageRecipient struct {
	channel, ts string
}

type pendingBlockImage struct {
	waiters  map[imageRecipient]func(any)
	consumed bool
}

type blockImageRequest struct {
	variant   blockImageVariant
	url       string
	fetcher   core.ImageFetcher
	recipient imageRecipient
	send      func(any)
}

func blockImageWarm(fetcher core.ImageFetcher, k blockImageVariant) bool {
	if _, warm := fetcher.Prerendered(k.key, k.cells, k.protocol); warm {
		return true
	}
	_, warm := fetcher.Cached(k.key, k.pixels)
	return warm
}

// recordSettled runs with f.mu held.
func (f *ImageFetches) recordSettled(k blockImageVariant) {
	if f == &eagerImageFetches {
		return
	}
	if f.settled == nil {
		f.settled = memcache.New[blockImageVariant, struct{}](blockImageSettledLimit)
	}
	f.settled.Set(k, struct{}{}, 1)
}

func (f *ImageFetches) consume(k blockImageVariant) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p := f.pending[k]; p != nil {
		// The fetcher can publish its memo before Fetch returns.
		p.consumed = true
	}
	if f.settled != nil {
		f.settled.Delete(k)
	}
}

func (f *ImageFetches) enqueue(req blockImageRequest) {
	k := req.variant
	f.mu.Lock()
	if p := f.pending[k]; p != nil {
		if req.send != nil {
			p.waiters[req.recipient] = req.send
		}
		f.mu.Unlock()
		return
	}

	// A measured placeholder may become visible after another message
	// or pane already warmed its variant. Refresh it without another
	// Fetch, keeping the settled record until a warm render draws it.
	if blockImageWarm(req.fetcher, k) {
		f.recordSettled(k)
		f.mu.Unlock()
		if req.send != nil {
			go req.send(BlockImageReadyMsg{
				Channel: req.recipient.channel, TS: req.recipient.ts,
				URL: req.url, ReqID: debuglog.NextReqID(),
			})
		}
		return
	}
	if f.settled != nil {
		if _, settled := f.settled.Get(k); settled {
			f.mu.Unlock()
			return
		}
	}

	p := &pendingBlockImage{waiters: make(map[imageRecipient]func(any))}
	if req.send != nil {
		p.waiters[req.recipient] = req.send
	}
	if f.pending == nil {
		f.pending = make(map[blockImageVariant]*pendingBlockImage)
	}
	f.pending[k] = p
	f.mu.Unlock()
	go f.fetch(req)
}

func (f *ImageFetches) fetch(req blockImageRequest) {
	k := req.variant
	reqID := debuglog.NextReqID()
	fetchStart := time.Now()
	debuglog.ImgFetch("enqueue: key=%s url=%s panel=blockkit channel=%s ts=%s req_id=%d",
		k.key, req.url, req.recipient.channel, req.recipient.ts, reqID)
	_, err := req.fetcher.Fetch(context.Background(), imgpkg.FetchRequest{
		Key: k.key, URL: req.url, Target: k.pixels, CellTarget: k.cells,
		ReqID: reqID, Gated: true,
	})

	f.mu.Lock()
	p := f.pending[k]
	delete(f.pending, k)
	if !p.consumed || err != nil {
		f.recordSettled(k)
	}
	f.mu.Unlock()

	if err != nil {
		debuglog.ImgFetch("dispatch: key=%s req_id=%d total_ms=%d kind=failed (blockkit) err=%v",
			k.key, reqID, time.Since(fetchStart).Milliseconds(), err)
		return
	}
	debuglog.ImgFetch("dispatch: key=%s req_id=%d total_ms=%d kind=ready (blockkit)",
		k.key, reqID, time.Since(fetchStart).Milliseconds())
	for recipient, send := range p.waiters {
		send(BlockImageReadyMsg{Channel: recipient.channel, TS: recipient.ts, URL: req.url, ReqID: reqID})
	}
}

// computeBlockImageTarget chooses (cols, rows) for an image block
// render. Width is bounded by the caller's content width (and
// Context.MaxCols if set); height is capped at Context.MaxRows
// (default 20). Aspect ratio is derived from b.Width/b.Height when
// the block declares them, otherwise a 16:9 default is assumed
// (slack-go v0.23.0's ImageBlock doesn't expose source dims).
//
// Returns a zero point when CellPixels are missing — the caller
// must fall back to the textual link in that case.
func computeBlockImageTarget(b ImageBlock, ctx Context, width int) image.Point {
	if ctx.CellPixels.X <= 0 || ctx.CellPixels.Y <= 0 {
		return image.Point{}
	}
	aspect := 16.0 / 9.0
	if b.Width > 0 && b.Height > 0 {
		aspect = float64(b.Width) / float64(b.Height)
	}
	cellRatio := float64(ctx.CellPixels.X) / float64(ctx.CellPixels.Y)
	maxRows := ctx.MaxRows
	if maxRows <= 0 {
		maxRows = 20
	}
	maxCols := width
	if ctx.MaxCols > 0 && ctx.MaxCols < maxCols {
		maxCols = ctx.MaxCols
	}
	rows := maxRows
	cols := int(float64(rows) * aspect / cellRatio)
	if cols > maxCols {
		cols = maxCols
		rows = int(float64(cols) * cellRatio / aspect)
	}
	if rows < 1 || cols < 1 {
		return image.Point{}
	}
	return image.Pt(cols, rows)
}

// fetchOrPlaceholder is the core fetch+render flow shared by image
// blocks (Task 10), section image accessories (Task 11), and legacy
// attachment image_url (Task 13).
//
// Returns rendered lines + side-channel output + the hit rect for
// click handling; ok is true if the function did the work (lines
// returned), false if the caller should fall back — e.g., empty URL.
// The side-channel output is a kitty flush for kitty, a sixel
// placement row for sixel (see sideChannelOutput).
//
// rowStart is the row index within the caller's RenderResult.Lines
// where this image will land — used to populate HitRect.RowStart and
// the sixel placement row.
func fetchOrPlaceholder(url string, target image.Point, ctx Context, rowStart int) (
	[]string, []func(io.Writer) error, map[int]SixelEntry, HitRect, bool,
) {
	if url == "" || ctx.Policy.Decide(url) != imgpkg.Load {
		return nil, nil, nil, HitRect{}, false
	}
	perf := ctx.Perf // local alias; nil disables timing
	key := urlCacheKey(url)
	pixelTarget := image.Pt(target.X*ctx.CellPixels.X, target.Y*ctx.CellPixels.Y)

	hit := HitRect{
		RowStart: rowStart,
		RowEnd:   rowStart + target.Y,
		ColStart: 0,
		ColEnd:   target.X,
		URL:      url,
	}
	variant := blockImageVariant{key: key, cells: target, pixels: pixelTarget, protocol: ctx.Protocol}
	// Encoded output may still be cached even when the decoded memo
	// has evicted this variant.
	if pr, ok := ctx.Fetcher.Prerendered(key, target, ctx.Protocol); ok {
		if state := ctx.VisibleImageFetches; state != nil {
			state.consume(variant)
		}
		fl, sxl := sideChannelOutput(key, ctx.Protocol, pr.OnFlush, pr.Fallback, rowStart, target)
		return pr.Lines, fl, sxl, hit, true
	}

	var cachedT0 time.Time
	if perf != nil {
		cachedT0 = time.Now()
	}
	img, cached := ctx.Fetcher.Cached(key, pixelTarget)
	if perf != nil {
		perf.imgCachedCheckTotal += time.Since(cachedT0)
		perf.imgCachedCheckCount++
	}
	if !cached {
		req := blockImageRequest{
			variant: variant,
			url:     url, fetcher: ctx.Fetcher,
			recipient: imageRecipient{channel: ctx.Channel, ts: ctx.MessageTS},
			send:      ctx.SendMsg,
		}
		var flushes []func(io.Writer) error
		if state := ctx.VisibleImageFetches; state != nil {
			// Capture only the request and its tracker, not the render
			// context (which holds text closures and message data).
			enqueue := sync.OnceFunc(func() { state.enqueue(req) })
			flushes = []func(io.Writer) error{func(io.Writer) error {
				enqueue()
				return nil
			}}
		} else {
			eagerImageFetches.enqueue(req)
		}
		var phT0 time.Time
		if perf != nil {
			phT0 = time.Now()
		}
		ph := blockPlaceholder(target)
		if perf != nil {
			perf.imgPlaceholderTotal += time.Since(phT0)
			perf.imgPlaceholderCount++
		}
		return ph, flushes, nil, hit, true
	}
	if state := ctx.VisibleImageFetches; state != nil {
		state.consume(variant)
	}

	// Compatibility path for decoded images populated without a cell
	// target, or fetchers that do not prerender.
	if ctx.Protocol == imgpkg.ProtoKitty && ctx.KittyRender != nil {
		var kT0 time.Time
		if perf != nil {
			kT0 = time.Now()
		}
		out := ctx.KittyRender.RenderKey("F-"+key, img, target)
		if perf != nil {
			perf.imgKittyTotal += time.Since(kT0)
			perf.imgKittyCount++
		}
		var fl []func(io.Writer) error
		if out.OnFlush != nil {
			fl = []func(io.Writer) error{out.OnFlush}
		}
		return out.Lines, fl, nil, hit, true
	}
	var riT0 time.Time
	if perf != nil {
		riT0 = time.Now()
	}
	out := imgpkg.RenderImage(ctx.Protocol, img, target)
	if perf != nil {
		perf.imgRenderImageTotal += time.Since(riT0)
		perf.imgRenderImageCount++
	}
	fl, sxl := sideChannelOutput(key, ctx.Protocol, out.OnFlush, out.Fallback, rowStart, target)
	return out.Lines, fl, sxl, hit, true
}

// sideChannelOutput splits a Render's optional OnFlush side effect
// into the form the caller should ship to the terminal.
//
// Kitty uploads are position-independent APC commands: emitting them
// from View via the side-channel writer is correct, and re-emitting
// the same image id is a harmless no-op. Sixel is the opposite: the
// flush writes the raw DCS pixel stream, which the terminal paints at
// the CURRENT cursor position, and nothing tracks the result for
// erase. Running that flush from every View smeared image pixels over
// whatever row the cursor last touched - the screen corruption seen
// while scrolling image-heavy channels. So sixel rides the placement
// pipeline instead: the bytes and the halfblock fallback come back as
// a SixelRows entry keyed at rowStart, and the pane's painter
// positions, repaints and erases it like any other image (the same
// split imgrender.RenderBlock applies to legacy file attachments).
//
// key is the fetcher's cache key for the image (the "BK-" URL hash).
// It flows into the placement's identity so the painter detects a
// different image in the same slot without hashing the payload - the
// block payloads are often hundreds of KB, and the identity is
// recomputed every frame.
//
// Returns (nil, nil) when onFlush is nil or fails: the image then
// renders as its reserved placeholder rows, never as a stray paint.
func sideChannelOutput(
	key string,
	proto imgpkg.Protocol,
	onFlush func(io.Writer) error,
	fallback []string,
	rowStart int,
	target image.Point,
) ([]func(io.Writer) error, map[int]SixelEntry) {
	if onFlush == nil {
		return nil, nil
	}
	if proto != imgpkg.ProtoSixel {
		return []func(io.Writer) error{onFlush}, nil
	}
	var bb bytes.Buffer
	if err := onFlush(&bb); err != nil {
		return nil, nil
	}
	return nil, map[int]SixelEntry{
		rowStart: {Key: key, Bytes: bb.Bytes(), Fallback: fallback, Height: target.Y, Width: target.X},
	}
}

// blockPlaceholder produces a target.Y-row block of theme-surface-
// colored spaces, with a single "⏳ loading…" cell on the middle row.
// The placeholder reserves layout space so the message doesn't reflow
// when the image lands (causing visible scroll jumps).
func blockPlaceholder(target image.Point) []string {
	bg := lipgloss.NewStyle().Background(styles.SurfaceDark)
	pad := strings.Repeat(" ", target.X)
	row := bg.Render(pad)
	out := make([]string, target.Y)
	for i := range out {
		out[i] = row
	}
	if target.Y > 0 {
		mid := target.Y / 2
		label := "⏳ loading…"
		w := lipgloss.Width(label)
		if w <= target.X {
			leftPad := (target.X - w) / 2
			out[mid] = bg.Render(strings.Repeat(" ", leftPad)) + bg.Render(label) +
				bg.Render(strings.Repeat(" ", target.X-leftPad-w))
		}
	}
	return out
}

// BlockImageReadyMsg tells the host to refresh one message after its
// Block Kit image is available. ReqID correlates the fetch logs.
type BlockImageReadyMsg struct {
	Channel string
	TS      string
	URL     string
	ReqID   uint64
}
