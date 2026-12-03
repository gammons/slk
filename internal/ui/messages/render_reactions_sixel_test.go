package messages

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/gammons/slk/internal/bubbles/entrylist"
	emojiutil "github.com/gammons/slk/internal/emoji"
	imgpkg "github.com/gammons/slk/internal/image"
	"github.com/gammons/slk/internal/ui/imgrender"
)

// reactionRC builds a render context the way the inline-emoji tests do,
// with the given workspace customs and a warm fetcher for url.
func reactionRC(url string, customs map[string]string) *RenderContext {
	return &RenderContext{
		Emoji: EmojiContext{
			PlaceCtx: emojiutil.PlaceContext{Fetcher: warmInlineFetcher(url)},
			Cells:    2,
			Customs:  customs,
		},
		Images: reactionRenderer(),
	}
}

func reactionRenderer() *imgrender.Renderer {
	r := imgrender.NewRenderer()
	r.SetContext(imgrender.ImageContext{Protocol: imgpkg.ProtoSixel})
	return r
}

// A custom reaction renders as a sixel placement in the pill line, and
// a standard reaction on the same message keeps its glyph: the marker
// split follows #523's rule. The pill's hit rect covers the image's
// cells, and the count digit follows the image.
func TestRenderMessage_ReactionPillCustomEmojiSixel(t *testing.T) {
	enableInlineSixel(t)
	const url = "https://emoji.slack-edge.com/T1/thanks/abc.png"
	rc := reactionRC(url, map[string]string{"thanks-ty": url})
	msg := MessageItem{
		TS: "1.0", UserID: "U1", UserName: "alice", Text: "hello",
		Reactions: []ReactionItem{
			{Emoji: "thanks-ty", Count: 2},
			{Emoji: "thumbsup", Count: 1},
		},
	}
	out := RenderMessage(msg, 60, rc, RenderOptions{SixelRows: true})

	if containsInlineMarker(out.Content) {
		t.Fatalf("marker leaked into the content: %q", out.Content)
	}
	// Exactly one sixel image: the custom pill. The standard pill's
	// glyph is text, and the body has no images.
	if len(out.SixelRows) != 1 {
		t.Fatalf("SixelRows = %d, want the custom pill's one", len(out.SixelRows))
	}
	sx := out.SixelRows[0]
	if sx.width != 2 || sx.height != 1 {
		t.Fatalf("image footprint = %dx%d, want 2x1", sx.width, sx.height)
	}
	if len(sx.bytes) == 0 {
		t.Fatal("image carries no sixel payload")
	}
	// The payload carries the transparent-background introducer (#548):
	// unpainted pixels stay transparent, so the sixel cursor advance
	// leaves the count digit and the neighbouring pills untouched — the
	// black square the avatar margins were built for does not reproduce
	// on a themed pill.
	if !bytes.HasPrefix(sx.bytes, []byte("\x1bP0;1;8q")) {
		t.Errorf("pill payload header = %q, want the P2=1 transparent introducer", sx.bytes[:min(12, len(sx.bytes))])
	}

	plain := strings.Split(ansi.Strip(out.Content), "\n")
	reactionRow := -1
	for i, l := range plain {
		if strings.Contains(l, "2") && strings.Contains(l, "👍") {
			reactionRow = i
			break
		}
	}
	if reactionRow < 0 {
		t.Fatalf("no reaction row in:\n%s", out.Content)
	}
	if sx.row != reactionRow {
		t.Errorf("image row = %d, want the reaction line's %d", sx.row, reactionRow)
	}
	// The image sits where the pill's emoji was; the count digit follows
	// the two blank cells the marker left.
	line := plain[reactionRow]
	idx := strings.Index(line, "2")
	if idx < 2 || line[idx-2:idx] != "  " {
		t.Errorf("pill line = %q, want two image cells before the count", line)
	}
	if !strings.Contains(line, "👍") {
		t.Errorf("standard pill glyph missing beside the image: %q", line)
	}

	// The pill's hit rect covers the image's two cells and its count.
	found := false
	for _, h := range out.Hits {
		if h.Kind != entrylist.HitReaction || h.RowStart != reactionRow {
			continue
		}
		found = true
		if h.ColEnd-h.ColStart < 2 {
			t.Errorf("reaction hit width = %d, want at least the image's 2 cells", h.ColEnd-h.ColStart)
		}
	}
	if !found {
		t.Fatal("no reaction hit on the image's row")
	}
}

// A reaction whose emoji failed to fetch before falls back to the
// :name: text, and no marker is written for it.
func TestRenderMessage_ReactionPillFailedFetchFallsBack(t *testing.T) {
	enableInlineSixel(t)
	const url = "https://emoji.slack-edge.com/T1/pepo-perfect/abc.png"
	f := newFakePlaceFetcher()
	f.err = errors.New("fetch failed")
	// Prime the negative cache: a throwaway sink's cold Place spawns the
	// failing fetch; once it lands, Place declines.
	throwaway := emojiutil.NewInlineSixel(emojiutil.PlaceContext{Fetcher: f}, 2, imgpkg.ProtoSixel)
	throwaway.Place(url)
	for i := 0; i < 200; i++ {
		if _, ok := throwaway.Place(url); !ok {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if _, ok := throwaway.Place(url); ok {
		t.Fatal("precondition: the failed URL was not negatively cached")
	}

	rc := &RenderContext{
		Emoji: EmojiContext{
			PlaceCtx: emojiutil.PlaceContext{Fetcher: f},
			Cells:    2,
			Customs:  map[string]string{"pepo-perfect": url},
		},
		Images: reactionRenderer(),
	}
	msg := MessageItem{
		TS: "1.0", UserID: "U1", UserName: "alice", Text: "hello",
		Reactions: []ReactionItem{{Emoji: "pepo-perfect", Count: 3}},
	}
	out := RenderMessage(msg, 60, rc, RenderOptions{SixelRows: true})

	if containsInlineMarker(out.Content) {
		t.Fatalf("marker leaked into the content: %q", out.Content)
	}
	if len(out.SixelRows) != 0 {
		t.Fatalf("SixelRows = %d, want none for a failed fetch", len(out.SixelRows))
	}
	if !strings.Contains(ansi.Strip(out.Content), ":pepo-perfect:3") {
		t.Errorf("pill did not fall back to its :name: text:\n%s", ansi.Strip(out.Content))
	}
}

// A cold emoji reserves its cells and records no image until the fetch
// lands: the marker resolves to blank cells with no SixelRow.
func TestRenderMessage_ReactionPillColdEmoji(t *testing.T) {
	enableInlineSixel(t)
	const url = "https://emoji.slack-edge.com/T1/cold/abc.png"
	// A fetcher with no prerender: the sink goes cold and spawns a
	// fetch that succeeds into the empty result, so nothing warms.
	rc := &RenderContext{
		Emoji: EmojiContext{
			PlaceCtx: emojiutil.PlaceContext{Fetcher: newFakePlaceFetcher()},
			Cells:    2,
			Customs:  map[string]string{"cold": url},
		},
		Images: reactionRenderer(),
	}
	msg := MessageItem{
		TS: "1.0", UserID: "U1", UserName: "alice", Text: "hello",
		Reactions: []ReactionItem{{Emoji: "cold", Count: 1}},
	}
	out := RenderMessage(msg, 60, rc, RenderOptions{SixelRows: true})

	if containsInlineMarker(out.Content) {
		t.Fatalf("marker leaked into the content: %q", out.Content)
	}
	if len(out.SixelRows) != 0 {
		t.Fatalf("SixelRows = %d, want none while the emoji is cold", len(out.SixelRows))
	}
}
