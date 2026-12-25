// Package imgrender draws inline image attachments for messages and threads.
package imgrender

import (
	"bytes"
	"context"
	"image"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/muesli/reflow/truncate"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/debuglog"
	imgpkg "github.com/gammons/slk/internal/image"
	"github.com/gammons/slk/internal/memcache"
	"github.com/gammons/slk/internal/ui/messages/blockkit"
	"github.com/gammons/slk/internal/ui/styles"
)

// ImageContext bundles the dependencies a Renderer needs. If SendMsg is
// nil, fetches still complete but do not invalidate the placeholder.
type ImageContext struct {
	Protocol    imgpkg.Protocol
	Fetcher     core.ImageFetcher
	KittyRender *imgpkg.KittyRenderer
	CellPixels  image.Point
	// MaxRows caps the height of an inline image in terminal rows.
	MaxRows int
	// MaxCols caps the width of an inline image in terminal columns.
	// 0 disables the column cap (width-only bounded by the message
	// pane).
	MaxCols int
	// Policy decides which image URLs load ([general]
	// image_loading). Nil loads every URL.
	Policy  *imgpkg.LoadPolicy
	SendMsg func(tea.Msg)
}

// ImageReadyMsg tells the host which message to redraw. ReqID correlates
// the notification with its load in the debug log.
type ImageReadyMsg struct {
	Channel string
	TS      string
	Key     string
	ReqID   uint64
	scope   *fetchScope
}

// Current reports whether the requesting renderer still uses this scope.
// Check it when handling the notification: navigation may have retired
// the scope after the worker queued the message.
func (m ImageReadyMsg) Current() bool {
	return m.scope == nil || !m.scope.retired.Load()
}

// ThumbSpec describes a single available thumbnail for an image.
// imgrender keeps its own copy (rather than importing messages.ThumbSpec)
// so messages can later import imgrender without creating an import
// cycle. messages converts at the call site.
type ThumbSpec struct {
	URL string
	W   int
	H   int
}

// Hit is one inline-image hit-rect, expressed in coordinates relative
// to a single rendered block. The host panel translates these to its
// own per-entry / viewport coordinate system.
type Hit struct {
	RowStartInEntry int
	RowEndInEntry   int // exclusive
	ColStart        int
	ColEnd          int // exclusive
	FileID          string
	AttIdx          int
}

// SixelEntry holds the pre-computed sixel bytes for one inline image,
// plus the halfblock fallback used when the image is only partially
// visible (sixel cannot emit a half-image).
type SixelEntry struct {
	// Key is the stable image cache key (file ID + thumb suffix), the
	// content identity that lets the painter detect a byte-for-byte
	// different image in the same slot. Empty when no stable key exists
	// (blockkit-derived entries); the messages pane then hashes the
	// payload once at construction.
	Key      string
	Bytes    []byte
	Fallback []string
	Height   int
	Width    int
}

// computeImageTarget chooses (cols, rows) for an inline image render.
// Aspect ratio is preserved. rows is capped at ctx.MaxRows; cols is
// capped at min(availWidth, ctx.MaxCols). Returns image.Point{} when
// the attachment has no usable thumbnail or the cell metrics are zero.
//
// The largest thumb in the slice is used as the source aspect ratio
// (matching the existing messages-pane behavior).
func computeImageTarget(thumbs []ThumbSpec, ctx ImageContext, availWidth int) image.Point {
	if len(thumbs) == 0 || ctx.CellPixels.X <= 0 || ctx.CellPixels.Y <= 0 {
		debuglog.ImgRender("computeImageTarget: thumbs=%d cell_px=(%d,%d) → zero target",
			len(thumbs), ctx.CellPixels.X, ctx.CellPixels.Y)
		return image.Point{}
	}
	largest := thumbs[len(thumbs)-1]
	if largest.W <= 0 || largest.H <= 0 {
		debuglog.ImgRender("computeImageTarget: largest_thumb_dims=(%d,%d) → zero target",
			largest.W, largest.H)
		return image.Point{}
	}
	aspect := float64(largest.W) / float64(largest.H)
	cellRatio := float64(ctx.CellPixels.X) / float64(ctx.CellPixels.Y)

	rows := ctx.MaxRows
	if rows <= 0 {
		rows = 20
	}
	maxCols := availWidth
	if ctx.MaxCols > 0 && ctx.MaxCols < maxCols {
		maxCols = ctx.MaxCols
	}
	cols := int(float64(rows) * aspect / cellRatio)
	if cols < 1 {
		cols = 1
	}
	clamped := false
	if cols > maxCols {
		cols = maxCols
		rows = int(float64(cols) * cellRatio / aspect)
		clamped = true
	}
	if rows < 1 {
		rows = 1
	}
	debuglog.ImgRender("computeImageTarget: natural=(%d,%d) avail_cols=%d MaxCols=%d MaxRows=%d cell_px=(%d,%d) target=(%d,%d) clamped_to_cols=%v",
		largest.W, largest.H, availWidth, ctx.MaxCols, ctx.MaxRows,
		ctx.CellPixels.X, ctx.CellPixels.Y, cols, rows, clamped)
	return image.Pt(cols, rows)
}

// imageGap is the blank column between two images that share a row.
// One cell keeps their hit rects from touching and keeps the pictures
// from painting into each other.
const imageGap = 1

// imagePlacement is one image in a packed gallery. Col and Row are the
// top-left cell within the gallery; Cols and Rows are the cell size to
// render, which may be smaller than the natural size the caller passed.
type imagePlacement struct {
	Index int
	Col   int
	Row   int
	Cols  int
	Rows  int
}

// packImageRows lays sizes out left to right, wrapping to a new row when
// the next image does not fit. sizes are cell footprints already capped
// the way a single image would be (computeImageTarget); this function
// does not apply MaxRows or MaxCols again.
//
// One image is returned unchanged, even when it is wider than width, so
// a message with a single image keeps the footprint it has today.
//
// Two or more images are scaled down, preserving aspect, so each is at
// most half the pane (minus the gap) and never wider than the pane.
// Images that already fit in that slot keep their size, which lets a
// row hold more than two small pictures. Width below 1 is treated as 1,
// and every cell is at least 1×1.
func packImageRows(sizes []image.Point, width int) []imagePlacement {
	if len(sizes) == 0 {
		return nil
	}
	if width < 1 {
		width = 1
	}
	fitted := make([]image.Point, len(sizes))
	if len(sizes) == 1 {
		fitted[0] = clampCell(sizes[0])
	} else {
		slot := (width - imageGap) / 2
		if slot < 1 {
			slot = 1
		}
		for i, s := range sizes {
			fitted[i] = fitImageCells(clampCell(s), slot, width)
		}
	}
	out := make([]imagePlacement, 0, len(fitted))
	x, y, rowH := 0, 0, 0
	for i, s := range fitted {
		if x > 0 && x+imageGap+s.X > width {
			y += rowH
			x = 0
			rowH = 0
		}
		col := x
		if x > 0 {
			col = x + imageGap
		}
		out = append(out, imagePlacement{Index: i, Col: col, Row: y, Cols: s.X, Rows: s.Y})
		x = col + s.X
		if s.Y > rowH {
			rowH = s.Y
		}
	}
	return out
}

// clampCell forces a footprint to at least one cell on each axis.
func clampCell(s image.Point) image.Point {
	if s.X < 1 {
		s.X = 1
	}
	if s.Y < 1 {
		s.Y = 1
	}
	return s
}

// fitImageCells shrinks s so its width is at most the smaller of slot
// and pane. Height follows the width, and stays at least one row.
// A footprint that already fits is returned as it was given.
func fitImageCells(s image.Point, slot, pane int) image.Point {
	maxW := slot
	if pane < maxW {
		maxW = pane
	}
	if maxW < 1 {
		maxW = 1
	}
	if s.X <= maxW {
		return s
	}
	cols := maxW
	rows := int(float64(s.Y) * float64(cols) / float64(s.X))
	if rows < 1 {
		rows = 1
	}
	return image.Pt(cols, rows)
}

// buildPlaceholder produces a target.Y-row block with theme-surface
// background and a centered "⏳ Loading <name>..." indicator on the
// middle row. Used while image bytes are being fetched.
func buildPlaceholder(name string, target image.Point) []string {
	bg := lipgloss.NewStyle().Background(styles.SurfaceDark)
	pad := strings.Repeat(" ", target.X)
	emptyRow := bg.Render(pad)

	lines := make([]string, target.Y)
	for i := range lines {
		lines[i] = emptyRow
	}

	label := "⏳ Loading " + name + "..."
	labelW := lipgloss.Width(label)
	if labelW > target.X {
		// Truncate to fit. Use rune-safe slicing via a runes round-trip
		// — image labels are user-controlled file names and can contain
		// multi-byte UTF-8.
		if target.X > 1 {
			runes := []rune(label)
			// Conservatively trim to target.X-1 runes plus an ellipsis;
			// some runes are wide so the result may still be slightly
			// over, in which case we re-trim.
			for len(runes) > 0 {
				candidate := string(runes[:len(runes)-1]) + "…"
				if lipgloss.Width(candidate) <= target.X {
					label = candidate
					labelW = lipgloss.Width(label)
					break
				}
				runes = runes[:len(runes)-1]
			}
			if labelW > target.X {
				return lines
			}
		} else {
			return lines
		}
	}
	leftPad := (target.X - labelW) / 2
	rightPad := target.X - labelW - leftPad
	mid := target.Y / 2
	lines[mid] = bg.Render(strings.Repeat(" ", leftPad)) + bg.Render(label) + bg.Render(strings.Repeat(" ", rightPad))
	return lines
}

// Block is the per-attachment input to RenderBlock. Hosts construct it
// from their own attachment representation (e.g. messages.Attachment).
// Defining a local struct here avoids a circular import on the messages
// package.
type Block struct {
	Kind   string // "image" or anything else (non-image falls back to text)
	FileID string // Slack file ID; required for cache keys
	Name   string // user-visible filename (for placeholder label)
	URL    string // canonical URL for OSC 8 hyperlink in the legacy text fallback
	Thumbs []ThumbSpec
}

// BlockResult bundles RenderBlock's return values.
type BlockResult struct {
	Lines     []string
	Flushes   []func(io.Writer) error
	SixelRows map[int]SixelEntry
	Height    int
	Hit       Hit
}

// Renderer owns the inline image context and fetch state for one pane.
type Renderer struct {
	ctx         ImageContext
	scope       *fetchScope
	blockImages *blockkit.ImageFetches
}

// NewRenderer returns an empty Renderer. Hosts must call SetContext
// before RenderBlock can produce inline output (a zero-valued context
// falls through to the legacy text rendering, which is also the safe
// default during early app startup).
func NewRenderer() *Renderer {
	return &Renderer{}
}

// SetContext configures the inline-image rendering pipeline. May be
// called multiple times (e.g. when the prefetcher's tea.Program send
// fn becomes available). Resets the fetch-tracking state.
func (r *Renderer) SetContext(ctx ImageContext) {
	r.ctx = ctx
	r.ResetFailed()
}

// Context returns the current ImageContext (read-only).
func (r *Renderer) Context() ImageContext { return r.ctx }

// BlockImages provides fetch bookkeeping for Block Kit and link previews
// rendered in the same pane.
func (r *Renderer) BlockImages() *blockkit.ImageFetches {
	if r.blockImages == nil {
		r.blockImages = &blockkit.ImageFetches{}
	}
	return r.blockImages
}

// ResetFailed retires pending callbacks and forgets failures. Hosts
// call it on channel or thread switches so revisiting can retry.
func (r *Renderer) ResetFailed() {
	if s := r.scope; s != nil {
		s.mu.Lock()
		s.retired.Store(true)
		s.pending = nil
		s.settled = nil
		s.mu.Unlock()
	}
	r.scope = nil
	r.blockImages = nil
}

type imageVariant struct {
	key    string
	pixels image.Point
	cells  image.Point
}

type imageEntry struct {
	channel string
	ts      string
}

type pendingImage struct {
	first    imageEntry
	waiters  []imageEntry
	consumed bool
}

// Renderer context and callbacks belong to the UI goroutine. Workers share
// only one scope's bookkeeping, not the renderer or its current context.
type fetchScope struct {
	mu      sync.Mutex
	retired atomic.Bool
	pending map[imageVariant]*pendingImage
	settled *memcache.Cache[imageVariant, struct{}]
}

// Bound terminal outcomes, not render data. An unconsumed success is
// remembered too: an evicted memo must not trigger a new fetch on every
// ready-triggered rebuild. A warm render consumes that record.
const settledImageLimit = 1024

func (s *fetchScope) consume(v imageVariant) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.pending[v]; p != nil {
		p.consumed = true
	}
	if s.settled != nil {
		s.settled.Delete(v)
	}
}

func (r *Renderer) deferredLoad(v imageVariant, url, channel, ts string) func(io.Writer) error {
	if r.scope == nil {
		r.scope = &fetchScope{}
	}
	s, ctx := r.scope, r.ctx
	entry := imageEntry{channel: channel, ts: ts}
	started := false
	return func(io.Writer) error {
		// A cached entry flushes on every visible frame, but needs
		// to subscribe only once. This flag is UI-owned.
		if !started {
			started = true
			s.enqueue(ctx, v, url, entry)
		}
		return nil
	}
}

func (s *fetchScope) enqueue(ctx ImageContext, v imageVariant, url string, entry imageEntry) {
	s.mu.Lock()
	if s.retired.Load() {
		s.mu.Unlock()
		return
	}
	if p := s.pending[v]; p != nil {
		if entry != p.first && !slices.Contains(p.waiters, entry) {
			p.waiters = append(p.waiters, entry)
		}
		s.mu.Unlock()
		return
	}
	if s.settled != nil {
		if _, ok := s.settled.Get(v); ok {
			s.mu.Unlock()
			// A second hidden entry can become visible after the first
			// entry's load settled. Its placeholder still needs a redraw
			// if the same variant is now warm.
			if ctx.SendMsg != nil && attachmentCached(ctx, v) {
				go s.notifyReady(ctx, v, entry, debuglog.NextReqID())
			}
			return
		}
	}
	if s.pending == nil {
		s.pending = make(map[imageVariant]*pendingImage)
	}
	p := &pendingImage{first: entry}
	s.pending[v] = p
	pending := len(s.pending)
	s.mu.Unlock()

	reqID := debuglog.NextReqID()
	debuglog.ImgFetch("enqueue: key=%s url=%s panel=msgs channel=%s ts=%s req_id=%d fetching_set_size=%d",
		v.key, url, entry.channel, entry.ts, reqID, pending)
	go s.load(ctx, v, url, p, reqID)
}

func attachmentCached(ctx ImageContext, v imageVariant) bool {
	if _, ok := ctx.Fetcher.Prerendered(v.key, v.cells, ctx.Protocol); ok {
		return true
	}
	_, ok := ctx.Fetcher.Cached(v.key, v.pixels)
	return ok
}

func (s *fetchScope) load(ctx ImageContext, v imageVariant, url string, p *pendingImage, reqID uint64) {
	start := time.Now()
	if s.retired.Load() {
		return
	}
	// Another pane may have filled the memo while this entry was
	// hidden. Even then, send from the worker, not from View.
	warm := attachmentCached(ctx, v)
	var err error
	if !warm {
		_, err = ctx.Fetcher.Fetch(context.Background(), imgpkg.FetchRequest{
			Key: v.key, URL: url, Target: v.pixels, CellTarget: v.cells, ReqID: reqID, Gated: true,
		})
	}

	s.mu.Lock()
	if s.retired.Load() {
		s.mu.Unlock()
		return
	}
	delete(s.pending, v)
	if !p.consumed || err != nil {
		if s.settled == nil {
			s.settled = memcache.New[imageVariant, struct{}](settledImageLimit)
		}
		s.settled.Set(v, struct{}{}, 1)
	}
	s.mu.Unlock()

	if err != nil {
		debuglog.ImgFetch("complete: key=%s req_id=%d total_ms=%d kind=failed err=%v",
			v.key, reqID, time.Since(start).Milliseconds(), err)
		return
	}
	if ctx.SendMsg == nil || (!warm && !attachmentCached(ctx, v)) {
		return
	}
	debuglog.ImgFetch("dispatch: key=%s req_id=%d total_ms=%d kind=ready",
		v.key, reqID, time.Since(start).Milliseconds())
	s.notifyReady(ctx, v, p.first, reqID)
	for _, entry := range p.waiters {
		s.notifyReady(ctx, v, entry, reqID)
	}
}

func (s *fetchScope) notifyReady(ctx ImageContext, v imageVariant, entry imageEntry, reqID uint64) {
	if !s.retired.Load() {
		ctx.SendMsg(ImageReadyMsg{Channel: entry.channel, TS: entry.ts, Key: v.key, ReqID: reqID, scope: s})
	}
}

// RenderBlock returns the rendered rows + per-frame flushes + sixel
// sentinel rows + the image-hit footprint for one attachment. channel
// + ts identify the originating message for ImageReadyMsg routing
// when a fetch completes. baseRow is the absolute row index where this
// block's first row will land within the containing entry. attIdx is
// the index of this attachment within its parent message. contentColBase
// is the display column at which the message-content area begins
// within the entry's lines.
//
// Behavior matrix (matches the legacy renderAttachmentBlock):
//   - Non-image, ProtoOff, missing fetcher, missing FileID, or no
//     usable thumb -> single-line legacy "[Image|File] <url>" form.
//   - Cached bytes -> render via active protocol.
//   - Not cached -> reserved-height placeholder + load on visible flush.
func (r *Renderer) RenderBlock(att Block, channel, ts string, availWidth, baseRow, attIdx, contentColBase int) BlockResult {
	target, reason := r.inlineTarget(att, availWidth)
	if reason != "" {
		switch reason {
		// Keep the historical log lines. no_file_id has no file id to print.
		case "no_file_id":
			debuglog.ImgRender("RenderBlock: decision=legacy_text reason=no_file_id name=%q", att.Name)
		case "policy_ask":
			debuglog.ImgRender("RenderBlock: file_id=%s decision=not_loaded reason=policy_ask", att.FileID)
			return BlockResult{Lines: []string{renderNotLoadedLine(att, availWidth)}, Height: 1}
		default:
			debuglog.ImgRender("RenderBlock: file_id=%s decision=legacy_text reason=%s", att.FileID, reason)
		}
		return BlockResult{Lines: []string{renderLegacyLine(att, availWidth)}, Height: 1}
	}
	return r.renderAt(att, channel, ts, target, baseRow, attIdx, contentColBase)
}

// Inline reports whether RenderBlock would draw att as an image at
// availWidth, rather than as a one-line file link. A run of Inline
// attachments is what shares rows.
func (r *Renderer) Inline(att Block, availWidth int) bool {
	_, reason := r.inlineTarget(att, availWidth)
	return reason == ""
}

// inlineTarget is the gate RenderBlock and Inline share. reason is
// empty when att renders inline, and otherwise one of
// non_image_or_off, no_file_id, zero_target, no_thumb_url,
// policy_block, policy_ask.
func (r *Renderer) inlineTarget(att Block, availWidth int) (image.Point, string) {
	if att.Kind != "image" || r.ctx.Protocol == imgpkg.ProtoOff || r.ctx.Fetcher == nil {
		return image.Point{}, "non_image_or_off"
	}
	if att.FileID == "" {
		return image.Point{}, "no_file_id"
	}
	target := computeImageTarget(att.Thumbs, r.ctx, availWidth)
	if target.X <= 0 || target.Y <= 0 {
		return image.Point{}, "zero_target"
	}
	url, _ := pickThumb(att.Thumbs, target, r.ctx.CellPixels)
	if url == "" {
		return image.Point{}, "no_thumb_url"
	}
	// The load policy belongs in the gate rather than at the placement:
	// a held-back image draws one line fitted to the caller's
	// availWidth, and must not be packed into an image run.
	switch r.ctx.Policy.Decide(url) {
	case imgpkg.Block:
		return image.Point{}, "policy_block"
	case imgpkg.Ask:
		return image.Point{}, "policy_ask"
	}
	return target, ""
}

func pickThumb(thumbs []ThumbSpec, target, cellPx image.Point) (url, suffix string) {
	pixelTarget := image.Pt(target.X*cellPx.X, target.Y*cellPx.Y)
	imgThumbs := make([]imgpkg.ThumbSpec, len(thumbs))
	for i, t := range thumbs {
		imgThumbs[i] = imgpkg.ThumbSpec{URL: t.URL, W: t.W, H: t.H}
	}
	return imgpkg.PickThumb(imgThumbs, pixelTarget)
}

// renderAt draws att at an explicit cell target. The target's aspect
// is the caller's: a gallery passes the packed size, RenderBlock passes
// computeImageTarget's.
func (r *Renderer) renderAt(att Block, channel, ts string, target image.Point, baseRow, attIdx, contentColBase int) BlockResult {
	url, suffix := pickThumb(att.Thumbs, target, r.ctx.CellPixels)
	if url == "" {
		debuglog.ImgRender("RenderBlock: file_id=%s decision=legacy_text reason=no_thumb_url", att.FileID)
		return BlockResult{Lines: []string{renderLegacyLine(att, target.X)}, Height: 1}
	}
	pixelTarget := image.Pt(target.X*r.ctx.CellPixels.X, target.Y*r.ctx.CellPixels.Y)
	key := att.FileID + "-" + suffix

	hit := Hit{
		RowStartInEntry: baseRow,
		RowEndInEntry:   baseRow + target.Y,
		ColStart:        contentColBase,
		ColEnd:          contentColBase + target.X,
		FileID:          att.FileID,
		AttIdx:          attIdx,
	}

	v := imageVariant{key: key, pixels: pixelTarget, cells: target}
	out, ok := r.ctx.Fetcher.Prerendered(key, target, r.ctx.Protocol)
	decision := "prerendered"
	if !ok {
		img, cached := r.ctx.Fetcher.Cached(key, pixelTarget)
		if !cached {
			debuglog.ImgRender("RenderBlock: key=%s decision=placeholder_deferred", key)
			return BlockResult{
				Lines: buildPlaceholder(att.Name, target), Height: target.Y, Hit: hit,
				Flushes: []func(io.Writer) error{r.deferredLoad(v, url, channel, ts)},
			}
		}
		// Preserve the warm decoded fallback if only the encoded memo
		// was evicted (or the fetcher doesn't prerender).
		decision = "cached_slow"
		if r.ctx.Protocol == imgpkg.ProtoKitty && r.ctx.KittyRender != nil {
			out = r.ctx.KittyRender.RenderKey("F-"+key, img, target)
		} else {
			out = imgpkg.RenderImage(r.ctx.Protocol, img, target)
		}
	}
	if r.scope != nil {
		r.scope.consume(v)
	}

	var fl []func(io.Writer) error
	var sxlMap map[int]SixelEntry
	if r.ctx.Protocol == imgpkg.ProtoSixel {
		if out.OnFlush != nil {
			var bb bytes.Buffer
			if err := out.OnFlush(&bb); err == nil {
				sxlMap = map[int]SixelEntry{
					baseRow: {Key: key, Bytes: bb.Bytes(), Fallback: out.Fallback, Height: target.Y, Width: target.X},
				}
			}
		}
	} else if out.OnFlush != nil {
		fl = []func(io.Writer) error{out.OnFlush}
	}
	debuglog.ImgRender("RenderBlock: key=%s decision=%s proto=%v target=(%d,%d)",
		key, decision, r.ctx.Protocol, target.X, target.Y)
	return BlockResult{Lines: out.Lines, Flushes: fl, SixelRows: sxlMap, Height: target.Y, Hit: hit}
}

// ImageRun is a consecutive run of inline images drawn as one gallery.
// Lines are the gallery's rows. Hits and Sixels are relative to Lines:
// row 0 is Lines[0] and column 0 is the first cell of a line. The caller
// adds the entry's row offset and the message's content column.
type ImageRun struct {
	Lines   []string
	Flushes []func(io.Writer) error
	Sixels  []RunSixel
	Hits    []Hit
	Height  int
}

// RunSixel is one sixel image inside an ImageRun. Row is the index of
// its top line in Lines. Col is its display column on that line.
type RunSixel struct {
	Row, Col int
	Key      string
	Bytes    []byte
	Fallback []string
	Height   int
	Width    int
}

// RenderImageRun draws atts, which must all be inline images, as one
// gallery. A single image is not scaled: its footprint is RenderBlock's.
// Several images shrink so more than one can share a row, then wrap
// when the next one does not fit availWidth.
func (r *Renderer) RenderImageRun(atts []Block, channel, ts string, availWidth, attIdx0 int) ImageRun {
	if len(atts) == 0 {
		return ImageRun{}
	}
	sizes := make([]image.Point, len(atts))
	for i, att := range atts {
		target, reason := r.inlineTarget(att, availWidth)
		if reason != "" {
			sizes[i] = image.Pt(1, 1)
			continue
		}
		sizes[i] = target
	}
	places := packImageRows(sizes, availWidth)
	linesByIndex := make([][]string, len(atts))
	var flushes []func(io.Writer) error
	var sixels []RunSixel
	hits := make([]Hit, 0, len(places))
	for _, p := range places {
		res := r.renderAt(atts[p.Index], channel, ts, image.Pt(p.Cols, p.Rows), 0, attIdx0+p.Index, 0)
		linesByIndex[p.Index] = res.Lines
		flushes = append(flushes, res.Flushes...)
		// A text fallback (no thumb at this size) is one row and must
		// not keep the packed image hit. Inline runs do not hit it.
		if res.Hit.RowEndInEntry > res.Hit.RowStartInEntry {
			hits = append(hits, Hit{
				RowStartInEntry: p.Row,
				RowEndInEntry:   p.Row + p.Rows,
				ColStart:        p.Col,
				ColEnd:          p.Col + p.Cols,
				FileID:          atts[p.Index].FileID,
				AttIdx:          attIdx0 + p.Index,
			})
		}
		for row, sx := range res.SixelRows {
			sixels = append(sixels, RunSixel{
				Row: p.Row + row, Col: p.Col,
				Key: sx.Key, Bytes: sx.Bytes, Fallback: sx.Fallback,
				Height: sx.Height, Width: sx.Width,
			})
		}
	}
	lines := joinImageLines(places, linesByIndex)
	debuglog.ImgRender("RenderImageRun: images=%d avail=%d rows=%d", len(atts), availWidth, len(lines))
	return ImageRun{Lines: lines, Flushes: flushes, Sixels: sixels, Hits: hits, Height: len(lines)}
}

// joinImageLines stitches each image's rendered rows into gallery
// lines. Images on one row are top-aligned; a shorter image is padded
// with the message background so the next image stays in its column.
// places are in packImageRows order: row by row, left to right.
func joinImageLines(places []imagePlacement, lines [][]string) []string {
	if len(places) == 0 {
		return nil
	}
	pad := lipgloss.NewStyle().Background(styles.Background)
	blank := func(n int) string {
		if n <= 0 {
			return ""
		}
		return pad.Render(strings.Repeat(" ", n))
	}
	var out []string
	for i := 0; i < len(places); {
		rowY := places[i].Row
		j := i + 1
		rowH := places[i].Rows
		for j < len(places) && places[j].Row == rowY {
			if places[j].Rows > rowH {
				rowH = places[j].Rows
			}
			j++
		}
		for y := 0; y < rowH; y++ {
			var b strings.Builder
			cursor := 0
			for k := i; k < j; k++ {
				p := places[k]
				if p.Col > cursor {
					b.WriteString(blank(p.Col - cursor))
				}
				seg := ""
				src := lines[p.Index]
				if y < len(src) {
					seg = src[y]
				}
				if w := lipgloss.Width(seg); w < p.Cols {
					seg += blank(p.Cols - w)
				}
				b.WriteString(seg)
				cursor = p.Col + p.Cols
			}
			out = append(out, b.String())
		}
		i = j
	}
	return out
}

// renderLegacyLine returns the single-line "[Image] <name>" or
// "[File] <name>" fallback used when inline rendering is unavailable
// for an attachment. Mirrors the internal/ui/messages
// renderSingleAttachment helper (Bold marker style, underlined link
// style, OSC 8 wrapping the entire body, URL as label when name is
// empty), but takes an imgrender.Block to keep imgrender independent
// of the messages package.
func renderLegacyLine(att Block, availWidth int) string {
	marker := "[File]"
	if att.Kind == "image" {
		marker = "[Image]"
	}
	return markedLine(att, availWidth, marker)
}

// renderNotLoadedLine is the one-line form of an image the load policy
// is waiting on the user for (the I key).
//
// Three marker forms, widest first: the full hint, a short one for a
// narrow pane, and a last resort that still names the key. The full
// marker is 30 cells, so on a narrow pane it leaves no room for the file
// name and once overflowed availWidth on its own; see markedLine for why
// that matters.
func renderNotLoadedLine(att Block, availWidth int) string {
	return markedLine(att, availWidth,
		"[Image not loaded · I to load]",
		"[not loaded · I]",
		"[I]")
}

// markedLine draws a marker and att's name (or URL) as one hyperlinked,
// never-wrapping line. markers are the marker forms in preference order,
// widest first; the widest one that still leaves room for the label wins.
//
// The line must fit availWidth: the caller reports Height 1, so a wrap
// would shift every later attachment's rows in the entry and spread this
// one's click span over two rows, which ScanOsc8Spans cannot register
// (it only sees same-row spans), leaving it unclickable. availWidth is
// the content width the caller already wraps bodies to.
func markedLine(att Block, availWidth int, markers ...string) string {
	markerStyle := lipgloss.NewStyle().Foreground(styles.TextMuted).Bold(true)
	urlStyle := lipgloss.NewStyle().Foreground(styles.Primary).Underline(true)
	label := att.Name
	if label == "" {
		label = att.URL
	}

	marker := markers[0]
	if availWidth > 0 {
		marker, label = fitMarkedLine(markers, label, availWidth)
	}

	body := markerStyle.Render(marker)
	if label != "" {
		body += " " + urlStyle.Render(label)
	}
	// OSC 8 hyperlink: ESC ] 8 ;; URL ESC \ LABEL ESC ] 8 ;; ESC \
	return "\x1b]8;;" + att.URL + "\x1b\\" + body + "\x1b]8;;\x1b\\"
}

// fitMarkedLine picks the widest marker form that still leaves at least
// one cell for the label and truncates the label to what is left, so
// marker + " " + label never exceeds availWidth.
//
// When no form leaves room for a label, the narrowest is drawn alone,
// itself truncated if even that overflows. Returning an empty label is
// how the caller knows to drop the separating space.
func fitMarkedLine(markers []string, label string, availWidth int) (string, string) {
	for _, m := range markers {
		budget := availWidth - lipgloss.Width(m) - 1 // -1: the separating space
		if budget <= 0 {
			continue
		}
		if lipgloss.Width(label) > budget {
			label = truncate.StringWithTail(label, uint(budget), "…")
		}
		return m, label
	}
	m := markers[len(markers)-1]
	if lipgloss.Width(m) > availWidth {
		m = truncate.StringWithTail(m, uint(availWidth), "…")
	}
	return m, ""
}
