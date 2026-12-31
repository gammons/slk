package emojipicker

import (
	"context"
	goimage "image"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/gammons/slk/internal/emoji"
	imgpkg "github.com/gammons/slk/internal/image"
)

func sampleEntries() []emoji.EmojiEntry {
	return []emoji.EmojiEntry{
		{Name: "apple", Display: "🍎"},
		{Name: "rock", Display: "🪨"},
		{Name: "rocket", Display: "🚀"},
		{Name: "rose", Display: "🌹"},
		{Name: "zebra", Display: "🦓"},
	}
}

func TestOpenClose(t *testing.T) {
	m := New()
	m.SetEntries(sampleEntries())
	if m.IsVisible() {
		t.Fatal("expected not visible initially")
	}
	m.Open("ro")
	if !m.IsVisible() {
		t.Fatal("expected visible after Open")
	}
	m.Close()
	if m.IsVisible() {
		t.Fatal("expected not visible after Close")
	}
}

func TestPrefixFilterCaseInsensitive(t *testing.T) {
	m := New()
	m.SetEntries(sampleEntries())
	m.Open("RO")
	got := m.Filtered()
	wantNames := []string{"rock", "rocket", "rose"}
	if len(got) != len(wantNames) {
		t.Fatalf("expected %d filtered, got %d", len(wantNames), len(got))
	}
	for i, n := range wantNames {
		if got[i].Name != n {
			t.Errorf("filtered[%d] = %q, want %q", i, got[i].Name, n)
		}
	}
}

func TestMoonSearchShowsAndSelectsFaceMatchesPastFirstPage(t *testing.T) {
	m := New()
	m.SetEntries(emoji.BuildEntries(nil))
	m.Open("moon")
	if first, ok := m.SelectedEntry(); !ok || first.Name != "moon" {
		t.Fatalf("first moon match = %+v, %v; want the prefix match", first, ok)
	}
	const want = "new_moon_with_face"
	idx := -1
	for i, entry := range m.Filtered() {
		if entry.Name == want {
			idx = i
			break
		}
	}
	if idx < MaxVisible {
		t.Fatalf("%s index = %d; want a match reachable beyond the first page", want, idx)
	}
	for range idx + 1 {
		m.MoveDown()
	}
	if view := m.View(60); !strings.Contains(view, ":"+want+":") {
		t.Fatalf("scrolled picker does not show :%s:", want)
	}
	if m.SelectRow(MaxVisible) {
		t.Error("selected a row below the visible popup")
	}
	if !m.SelectRow(MaxVisible - 2) {
		t.Fatal("could not select the visible face match one row above the highlight")
	}
	if entry, ok := m.SelectedEntry(); !ok || entry.Name != want {
		t.Fatalf("clicked emoji = %+v, %v; want %s", entry, ok, want)
	}
}

func TestMoonWithFaceContainsSearchFindsAllFourFaces(t *testing.T) {
	m := New()
	m.SetEntries(emoji.BuildEntries(nil))
	m.Open("moon_with_face")
	view := m.View(60)
	for _, name := range []string{"first_quarter_moon_with_face", "full_moon_with_face", "last_quarter_moon_with_face", "new_moon_with_face"} {
		if !strings.Contains(view, ":"+name+":") {
			t.Errorf("missing face match %s from %q", name, view)
		}
	}
}

func TestEmptyQueryShowsFirstN(t *testing.T) {
	m := New()
	m.SetEntries(sampleEntries())
	m.Open("")
	if len(m.Filtered()) != len(sampleEntries()) {
		// MaxVisible=5 and we provided exactly 5 entries.
		t.Errorf("expected all entries visible, got %d", len(m.Filtered()))
	}
}

func TestMoveUpDownClamps(t *testing.T) {
	m := New()
	m.SetEntries(sampleEntries())
	m.Open("ro") // 3 results: rock, rocket, rose
	if m.Selected() != 0 {
		t.Errorf("initial selected = %d, want 0", m.Selected())
	}
	m.MoveDown()
	m.MoveDown()
	m.MoveDown() // clamp at 2
	if m.Selected() != 2 {
		t.Errorf("after 3 down on 3 items, selected = %d, want 2", m.Selected())
	}
	m.MoveUp()
	m.MoveUp()
	m.MoveUp() // clamp at 0
	if m.Selected() != 0 {
		t.Errorf("after 3 up, selected = %d, want 0", m.Selected())
	}
}

func TestSelectedEntry(t *testing.T) {
	m := New()
	m.SetEntries(sampleEntries())
	m.Open("ro")
	m.MoveDown() // rocket
	got, ok := m.SelectedEntry()
	if !ok {
		t.Fatal("expected selectedEntry ok=true")
	}
	if got.Name != "rocket" {
		t.Errorf("selected = %q, want rocket", got.Name)
	}
}

func TestSelectedEntryEmpty(t *testing.T) {
	m := New()
	m.SetEntries(sampleEntries())
	m.Open("zzz") // no matches
	if got, ok := m.SelectedEntry(); ok {
		t.Errorf("expected ok=false, got %+v", got)
	}
}

func TestSetEntriesWhileVisibleClampsSelection(t *testing.T) {
	m := New()
	m.SetEntries(sampleEntries())
	m.Open("ro")
	m.MoveDown()
	m.MoveDown() // selected=2 (rose)
	// Now restrict to a smaller list.
	m.SetEntries([]emoji.EmojiEntry{
		{Name: "rocket", Display: "🚀"},
	})
	got := m.Filtered()
	if len(got) != 1 {
		t.Fatalf("expected 1 filtered, got %d", len(got))
	}
	if m.Selected() != 0 {
		t.Errorf("expected selection clamped to 0, got %d", m.Selected())
	}
}

func TestSetQueryUpdatesFilter(t *testing.T) {
	m := New()
	m.SetEntries(sampleEntries())
	m.Open("ro")
	m.SetQuery("ros")
	got := m.Filtered()
	if len(got) != 1 || got[0].Name != "rose" {
		t.Errorf("expected only rose, got %+v", got)
	}
	if m.Selected() != 0 {
		t.Errorf("selection should reset on SetQuery, got %d", m.Selected())
	}
}

func TestViewEmptyWhenInvisible(t *testing.T) {
	m := New()
	m.SetEntries(sampleEntries())
	if m.View(40) != "" {
		t.Error("expected empty view when not visible")
	}
}

func TestViewNonEmptyWhenVisibleWithMatches(t *testing.T) {
	m := New()
	m.SetEntries(sampleEntries())
	m.Open("ro")
	if m.View(40) == "" {
		t.Error("expected non-empty view with matches")
	}
}

type fakeDropdownFetcher struct {
	prerender map[string]imgpkg.Render
}

func (f *fakeDropdownFetcher) Prerendered(key string, _ goimage.Point, _ imgpkg.Protocol) (imgpkg.Render, bool) {
	r, ok := f.prerender[key]
	return r, ok
}
func (f *fakeDropdownFetcher) Fetch(_ context.Context, _ imgpkg.FetchRequest) (imgpkg.FetchResult, error) {
	return imgpkg.FetchResult{}, nil
}

func TestDropdown_View_ImageMode_UsesPlacement(t *testing.T) {
	emoji.SetImageMode(true, 2)
	t.Cleanup(func() { emoji.SetImageMode(false, 2) })

	thumbURL := emoji.CDNBaseURL + "1f44d.png"
	ff := &fakeDropdownFetcher{
		prerender: map[string]imgpkg.Render{
			emoji.EmojiCacheKey(thumbURL): {
				Cells: goimage.Pt(2, 1),
				Lines: []string{"\U0010EEEE\U0010EEEE"},
			},
		},
	}

	var m Model
	m.SetEntries([]emoji.EmojiEntry{
		{Name: "thumbsup", Display: "\U0001F44D"},
		{Name: "thumbsdown", Display: "\U0001F44E"},
	})
	m.SetEmojiContext(EmojiContext{
		PlaceCtx: emoji.PlaceContext{Fetcher: ff},
		Cells:    2,
	})
	m.Open("thumbs")

	out := m.View(40)
	if !strings.Contains(out, "\U0010EEEE") {
		t.Errorf("autocomplete View does not contain kitty placeholder runes\noutput=%q", out)
	}
}

// TestDropdown_ResolvesCustomEmojiURL_AfterSetEmojiCustoms guards the
// wiring fix: the dropdown must consult the customs map at View() time
// for URL resolution. Without SetEmojiCustoms, m.emojiCtx.Customs stays
// empty/nil from startup forever (the initial SetEmojiContext is called
// before CustomEmojisLoadedMsg arrives), so custom emoji rows fall back
// to the placeholder glyph instead of the image.
func TestDropdown_ResolvesCustomEmojiURL_AfterSetEmojiCustoms(t *testing.T) {
	emoji.SetImageMode(true, 2)
	t.Cleanup(func() { emoji.SetImageMode(false, 2) })

	customURL := "https://emoji.slack-edge.com/T01/this-is-fine-fire/abc.gif"
	knownSGR := "\x1b[38;2;0;0;42m"
	placementLine := knownSGR + "\U0010EEEE\u0305\u0305\U0010EEEE\u0305\u030d\x1b[39m"

	ff := &fakeDropdownFetcher{
		prerender: map[string]imgpkg.Render{
			emoji.EmojiCacheKey(customURL): {
				Cells: goimage.Pt(2, 1),
				Lines: []string{placementLine},
			},
		},
	}

	var m Model
	m.SetEntries([]emoji.EmojiEntry{
		{Name: "this-is-fine-fire", Display: "\u25a1"}, // placeholder glyph for URL-backed
	})
	// Initial SetEmojiContext mirrors startup: empty Customs.
	m.SetEmojiContext(EmojiContext{
		PlaceCtx: emoji.PlaceContext{Fetcher: ff},
		Cells:    2,
		Customs:  nil, // <- the bug condition
	})
	// Now CustomEmojisLoadedMsg arrives via the new SetEmojiCustoms path.
	m.SetEmojiCustoms(map[string]string{
		"this-is-fine-fire": customURL,
	})

	m.Open("this-is-fine")

	view := m.View(40)
	if !strings.Contains(view, knownSGR) {
		t.Errorf("dropdown View does NOT contain image-ID SGR %q for the custom emoji — Customs not propagated to View()-time URL lookup", knownSGR)
		t.Logf("rendered view (first 200 chars): %q", view[:min(200, len(view))])
	}
}

// On a sixel terminal the dropdown cannot place kitty cells; it uses
// the prerendered half-block fallback instead of the square placeholder.
func TestDropdown_SixelFallbackPreview(t *testing.T) {
	emoji.SetImageMode(false, 2)
	emoji.SetSixelInlineMode(true, 2)
	t.Cleanup(func() {
		emoji.SetImageMode(false, 2)
		emoji.SetSixelInlineMode(false, 2)
	})

	const customURL = "https://emoji.slack-edge.com/T01/cat-roomba/abc.gif"
	fallback := "\U0001F7E7\U0001F7E7"
	ff := &fakeDropdownFetcher{
		prerender: map[string]imgpkg.Render{
			emoji.EmojiCacheKey(customURL): {
				Cells:    goimage.Pt(2, 1),
				Fallback: []string{fallback},
			},
		},
	}

	m := New()
	m.SetEntries([]emoji.EmojiEntry{{Name: "cat-roomba", Display: "□"}})
	m.SetEmojiContext(EmojiContext{
		PlaceCtx: emoji.PlaceContext{Fetcher: ff},
		Cells:    2,
		Customs:  map[string]string{"cat-roomba": customURL},
	})
	m.Open("cat-roomba")

	if view := m.View(40); !strings.Contains(view, fallback) {
		t.Fatalf("sixel dropdown shows no fallback preview: %q", view)
	}
}

func TestFrecentMatchesComeFirst(t *testing.T) {
	m := New()
	m.SetEntries(sampleEntries())
	m.Open("ro")
	m.SetFrecency(emoji.NewFrecency([]string{"rose", "rocket"}))

	var got []string
	for _, e := range m.Filtered() {
		got = append(got, e.Name)
	}
	if want := "rose rocket rock"; strings.Join(got, " ") != want {
		t.Errorf("filtered = %v, want %s", got, want)
	}
	if e, ok := m.SelectedEntry(); !ok || e.Name != "rose" {
		t.Errorf("selected = %v, want the most frecent match rose", e)
	}
}

func TestPopupRowsStayWithinNarrowWidth(t *testing.T) {
	m := New()
	entries := []emoji.EmojiEntry{
		{Name: "alpha", Display: "🍎"},
		{Name: "beta", Display: "🚀"},
	}
	m.SetEntries(entries)
	m.Open("")

	const width = 7 // popup outer width 5, inner width 3 (< marker 2 + preview 2 + gap 2)
	got := ansi.Strip(m.View(width))
	lines := strings.Split(got, "\n")

	const wantLines = 4 // top border + 2 body rows + bottom border
	if len(lines) != wantLines {
		t.Fatalf("View(%d) rendered %d lines, want %d (wrapped row shifts entries):\n%s", width, len(lines), wantLines, got)
	}
	if strings.Contains(lines[2], entries[0].Display) {
		t.Errorf("second body row %q contains first entry glyph %q (row shifted):\n%s", lines[2], entries[0].Display, got)
	}
	if strings.Contains(lines[1], entries[1].Display) {
		t.Errorf("first body row %q contains second entry glyph %q:\n%s", lines[1], entries[1].Display, got)
	}
}

// A skin-toned preview (a multi-codepoint glyph) falls back to the
// base emoji's single-codepoint glyph, the same gate message text
// applies, instead of tofu squares; a ZWJ sequence with no
// single-codepoint base leaves the preview cell empty and the
// shortcode column carries the entry.
func TestViewTonedPreviewFallsBackToBaseGlyph(t *testing.T) {
	emoji.SetGraphemeClusters(false)
	m := New()
	m.SetEntries([]emoji.EmojiEntry{
		{Name: "+1", Display: "\U0001F44D"},
		{Name: "+1_tone3", Display: "\U0001F44D\U0001F3FD"},
		{Name: "family", Display: "\U0001F468\u200d\U0001F469\u200d\U0001F466"},
	})
	m.Open("")
	view := ansi.Strip(m.View(40))
	rows := strings.Split(view, "\n")
	var tone, family, base string
	for _, r := range rows {
		switch {
		case strings.Contains(r, "+1_tone3"):
			tone = r
		case strings.Contains(r, "family"):
			family = r
		case strings.Contains(r, ":+1:"):
			base = r
		}
	}
	if tone == "" || family == "" || base == "" {
		t.Fatalf("picker rows missing:\n%s", view)
	}
	if !strings.Contains(base, "\U0001F44D") {
		t.Errorf("the base entry lost its glyph:\n%s", view)
	}
	if !strings.Contains(tone, "\U0001F44D") || strings.Contains(tone, "\U0001F44D\U0001F3FD") {
		t.Errorf("toned entry = %q, want the base glyph only", tone)
	}
	if strings.Contains(family, "\U0001F468\u200d") {
		t.Errorf("ZWJ entry rendered raw: %q", family)
	}
}
