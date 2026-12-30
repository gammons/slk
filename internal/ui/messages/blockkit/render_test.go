package blockkit

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/slack-go/slack"
)

func TestRenderEmptyBlocksProducesNoLines(t *testing.T) {
	r := Render(nil, Context{}, 80)
	if r.Height != 0 || len(r.Lines) != 0 {
		t.Errorf("got Height=%d Lines=%d, want 0/0", r.Height, len(r.Lines))
	}
}

func TestRenderDividerProducesHorizontalRule(t *testing.T) {
	r := Render([]Block{DividerBlock{}}, Context{}, 20)
	if r.Height != 1 {
		t.Fatalf("Height = %d, want 1", r.Height)
	}
	plain := ansi.Strip(r.Lines[0])
	if len([]rune(plain)) != 20 {
		t.Errorf("rune width = %d, want 20", len([]rune(plain)))
	}
	for _, ch := range plain {
		if ch != '─' && ch != '-' {
			t.Errorf("unexpected rune %q in divider %q", ch, plain)
			break
		}
	}
}

func TestRenderHeaderProducesBoldText(t *testing.T) {
	r := Render([]Block{HeaderBlock{Text: "Deploy successful"}}, Context{}, 80)
	if r.Height != 1 {
		t.Fatalf("Height = %d, want 1", r.Height)
	}
	plain := ansi.Strip(r.Lines[0])
	if !strings.Contains(plain, "Deploy successful") {
		t.Errorf("plain = %q, want it to contain header text", plain)
	}
}

func TestRenderHeaderTruncatesIfTooWide(t *testing.T) {
	long := strings.Repeat("X", 200)
	r := Render([]Block{HeaderBlock{Text: long}}, Context{}, 20)
	plain := ansi.Strip(r.Lines[0])
	if len([]rune(plain)) > 20 {
		t.Errorf("rune width = %d, want <= 20", len([]rune(plain)))
	}
}

func TestRenderUnknownBlockShowsTypePlaceholder(t *testing.T) {
	// Use "video" rather than "rich_text" — rich_text is a known
	// fall-through type that the renderer silently skips so it
	// doesn't add a placeholder next to the body text on every
	// user-typed message. See TestRenderRichTextProducesNoOutput.
	r := Render([]Block{UnknownBlock{Type: "video"}}, Context{}, 80)
	if r.Height != 1 {
		t.Fatalf("Height = %d", r.Height)
	}
	plain := ansi.Strip(r.Lines[0])
	if !strings.Contains(plain, "video") {
		t.Errorf("plain = %q, want it to mention type", plain)
	}
	if !strings.Contains(plain, "[unsupported block:") {
		t.Errorf("plain = %q, want '[unsupported block:' marker", plain)
	}
}

func TestRenderRichTextProducesNoOutput(t *testing.T) {
	// rich_text content is rendered by the host through Message.Text
	// (with content reconstructed via RichTextToMrkdwn when needed),
	// so the block renderer itself must emit zero lines for a
	// RichTextBlock — otherwise we'd double-render alongside the
	// text body.
	rt := RichTextBlock{Elements: []slack.RichTextElement{
		&slack.RichTextSection{
			Type: slack.RTESection,
			Elements: []slack.RichTextSectionElement{
				&slack.RichTextSectionTextElement{Type: slack.RTSEText, Text: "hello"},
			},
		},
	}}
	r := Render([]Block{rt}, Context{}, 80)
	if r.Height != 0 {
		t.Errorf("Height = %d, want 0 (rich_text rendered through Message.Text)", r.Height)
	}
	if len(r.Lines) != 0 {
		t.Errorf("Lines = %v, want empty", r.Lines)
	}
}

func TestRenderUnknownBlockOtherThanRichTextStillShowsPlaceholder(t *testing.T) {
	// Sanity: the unsupported marker should still appear for
	// genuinely unrecognized block types.
	r := Render([]Block{UnknownBlock{Type: "video"}}, Context{}, 80)
	if r.Height != 1 {
		t.Errorf("Height = %d, want 1 for unknown 'video' block", r.Height)
	}
	if len(r.Lines) == 0 || !strings.Contains(ansi.Strip(r.Lines[0]), "[unsupported block: video]") {
		t.Errorf("expected '[unsupported block: video]' marker, got %v", r.Lines)
	}
}

func TestRenderMultipleBlocksConcatInOrder(t *testing.T) {
	r := Render([]Block{
		HeaderBlock{Text: "First"},
		DividerBlock{},
		HeaderBlock{Text: "Second"},
	}, Context{}, 40)
	if r.Height != 3 {
		t.Fatalf("Height = %d, want 3", r.Height)
	}
	if !strings.Contains(ansi.Strip(r.Lines[0]), "First") {
		t.Errorf("Lines[0] = %q", ansi.Strip(r.Lines[0]))
	}
	if !strings.Contains(ansi.Strip(r.Lines[2]), "Second") {
		t.Errorf("Lines[2] = %q", ansi.Strip(r.Lines[2]))
	}
}

func TestRenderSectionTextOnly(t *testing.T) {
	ctx := Context{
		RenderText: func(s string, _ map[string]string) string { return s },
		WrapText:   func(s string, _ int) string { return s },
	}
	r := Render([]Block{SectionBlock{Text: "Hello world"}}, ctx, 40)
	if r.Height < 1 {
		t.Fatalf("Height = %d, want >= 1", r.Height)
	}
	if !strings.Contains(ansi.Strip(strings.Join(r.Lines, "\n")), "Hello world") {
		t.Errorf("rendered = %q", ansi.Strip(strings.Join(r.Lines, "\n")))
	}
}

func TestRenderSectionUsesRenderTextCallback(t *testing.T) {
	called := false
	ctx := Context{
		RenderText: func(s string, _ map[string]string) string {
			called = true
			return "[rendered]" + s
		},
		WrapText: func(s string, _ int) string { return s },
	}
	Render([]Block{SectionBlock{Text: "x"}}, ctx, 40)
	if !called {
		t.Error("RenderText callback was not invoked")
	}
}

func TestRenderSectionFieldsTwoColumnGrid(t *testing.T) {
	ctx := Context{
		RenderText: func(s string, _ map[string]string) string { return s },
		WrapText:   func(s string, _ int) string { return s },
	}
	r := Render([]Block{SectionBlock{
		Fields: []string{
			"Service\nweb",
			"Region\nus-east-1",
			"Status\nfiring",
		},
	}}, ctx, 80)
	all := ansi.Strip(strings.Join(r.Lines, "\n"))
	for _, want := range []string{"Service", "web", "Region", "us-east-1", "Status", "firing"} {
		if !strings.Contains(all, want) {
			t.Errorf("rendered missing %q: %q", want, all)
		}
	}
	// 3 fields with 2-col grid → 2 rows: row 1 has Service+Region,
	// row 2 has Status (single field on a 2-col row).
	if r.Height < 2 {
		t.Errorf("Height = %d, want >= 2 (two grid rows)", r.Height)
	}
}

func TestRenderSectionFieldsCollapseAtNarrowWidth(t *testing.T) {
	ctx := Context{
		RenderText: func(s string, _ map[string]string) string { return s },
		WrapText:   func(s string, _ int) string { return s },
	}
	r := Render([]Block{SectionBlock{
		Fields: []string{"A\n1", "B\n2"},
	}}, ctx, 30) // < narrowBreakpoint
	// Expected: stacked single-column. Strong assertion: no rendered
	// line contains BOTH "A" and "B".
	all := ansi.Strip(strings.Join(r.Lines, "\n"))
	if !strings.Contains(all, "A") || !strings.Contains(all, "B") {
		t.Errorf("missing field titles: %q", all)
	}
	for _, line := range r.Lines {
		plain := ansi.Strip(line)
		if strings.Contains(plain, "A") && strings.Contains(plain, "B") {
			t.Errorf("at narrow width, fields should be stacked but found both on one line: %q", plain)
		}
	}
}

func TestRenderSectionWithButtonAccessory(t *testing.T) {
	ctx := Context{
		RenderText: func(s string, _ map[string]string) string { return s },
		WrapText:   func(s string, _ int) string { return s },
	}
	r := Render([]Block{SectionBlock{
		Text:      "Ready to deploy?",
		Accessory: LabelAccessory{Kind: "button", Label: "Deploy"},
	}}, ctx, 80)
	all := ansi.Strip(strings.Join(r.Lines, "\n"))
	if !strings.Contains(all, "Ready to deploy?") {
		t.Errorf("missing body: %q", all)
	}
	if !strings.Contains(all, "[ Deploy ]") {
		t.Errorf("missing button label: %q", all)
	}
	// Side-by-side at width 80: body and button on at least one
	// shared row.
	foundShared := false
	for _, line := range r.Lines {
		plain := ansi.Strip(line)
		if strings.Contains(plain, "Ready") && strings.Contains(plain, "Deploy") {
			foundShared = true
			break
		}
	}
	if !foundShared {
		t.Error("expected body and button on at least one shared row at width 80")
	}
	if !r.Interactive {
		t.Error("Interactive should be true after rendering a button accessory")
	}
}

func TestRenderSectionWithSelectAccessory(t *testing.T) {
	ctx := Context{
		RenderText: func(s string, _ map[string]string) string { return s },
		WrapText:   func(s string, _ int) string { return s },
	}
	r := Render([]Block{SectionBlock{
		Text:      "Pick env:",
		Accessory: LabelAccessory{Kind: "static_select", Label: "production"},
	}}, ctx, 80)
	all := ansi.Strip(strings.Join(r.Lines, "\n"))
	if !strings.Contains(all, "production ▾") {
		t.Errorf("expected 'production ▾' in output, got %q", all)
	}
}

func TestRenderSectionWithOverflowAccessory(t *testing.T) {
	ctx := Context{
		RenderText: func(s string, _ map[string]string) string { return s },
		WrapText:   func(s string, _ int) string { return s },
	}
	r := Render([]Block{SectionBlock{
		Text:      "Options",
		Accessory: LabelAccessory{Kind: "overflow"},
	}}, ctx, 80)
	all := ansi.Strip(strings.Join(r.Lines, "\n"))
	if !strings.Contains(all, "⋯") {
		t.Errorf("expected '⋯' for overflow, got %q", all)
	}
}

func TestRenderSectionWithDatepickerAccessory(t *testing.T) {
	ctx := Context{
		RenderText: func(s string, _ map[string]string) string { return s },
		WrapText:   func(s string, _ int) string { return s },
	}
	r := Render([]Block{SectionBlock{
		Text:      "Pick date",
		Accessory: LabelAccessory{Kind: "datepicker", Label: "2026-04-30"},
	}}, ctx, 80)
	all := ansi.Strip(strings.Join(r.Lines, "\n"))
	if !strings.Contains(all, "📅") || !strings.Contains(all, "2026-04-30") {
		t.Errorf("expected date glyph and value, got %q", all)
	}
}

func TestRenderSectionAccessoryStacksAtNarrowWidth(t *testing.T) {
	ctx := Context{
		RenderText: func(s string, _ map[string]string) string { return s },
		WrapText:   func(s string, _ int) string { return s },
	}
	r := Render([]Block{SectionBlock{
		Text:      "Body",
		Accessory: LabelAccessory{Kind: "button", Label: "X"},
	}}, ctx, 30) // < narrowBreakpoint
	// Body and button must NOT share a row.
	for _, line := range r.Lines {
		plain := ansi.Strip(line)
		if strings.Contains(plain, "Body") && strings.Contains(plain, "X") {
			t.Errorf("at narrow width, body and accessory should stack: %q", plain)
		}
	}
}

func TestRenderContextBlockTextOnly(t *testing.T) {
	ctx := Context{
		RenderText: func(s string, _ map[string]string) string { return s },
		WrapText:   func(s string, _ int) string { return s },
	}
	r := Render([]Block{ContextBlock{
		Elements: []ContextElement{
			{Text: "Posted by"},
			{Text: "@gammons"},
			{Text: "·"},
			{Text: "2 min ago"},
		},
	}}, ctx, 80)
	if r.Height < 1 {
		t.Fatalf("Height = %d", r.Height)
	}
	plain := ansi.Strip(r.Lines[0])
	for _, want := range []string{"Posted by", "@gammons", "2 min ago"} {
		if !strings.Contains(plain, want) {
			t.Errorf("missing %q in %q", want, plain)
		}
	}
}

func TestRenderContextBlockWithImageElementsRendersAltText(t *testing.T) {
	// Phase 2: image elements render as bracketed alt text. Phase 3
	// will swap in actual inline images.
	ctx := Context{
		RenderText: func(s string, _ map[string]string) string { return s },
		WrapText:   func(s string, _ int) string { return s },
	}
	r := Render([]Block{ContextBlock{
		Elements: []ContextElement{
			{ImageURL: "https://example.com/icon.png", AltText: "icon"},
			{Text: "by gammons"},
		},
	}}, ctx, 80)
	plain := ansi.Strip(strings.Join(r.Lines, "\n"))
	if !strings.Contains(plain, "[icon]") {
		t.Errorf("expected '[icon]' (Phase 2 alt-text fallback), got %q", plain)
	}
	if !strings.Contains(plain, "by gammons") {
		t.Errorf("missing text element: %q", plain)
	}
}

func TestRenderActionsBlockSetsInteractive(t *testing.T) {
	r := Render([]Block{ActionsBlock{
		Elements: []ActionElement{
			{Kind: "button", Label: "Approve"},
			{Kind: "button", Label: "Deny"},
		},
	}}, Context{}, 80)
	if !r.Interactive {
		t.Error("Interactive should be true after rendering actions")
	}
	plain := ansi.Strip(strings.Join(r.Lines, "\n"))
	if !strings.Contains(plain, "[ Approve ]") || !strings.Contains(plain, "[ Deny ]") {
		t.Errorf("got %q", plain)
	}
}

func TestRenderSectionButtonAccessoryRecordsAHit(t *testing.T) {
	r := Render([]Block{SectionBlock{
		BlockID: "sec1",
		Text:    "Not the perfect gif?",
		Accessory: LabelAccessory{
			Kind: "button", Label: "Shuffle", ActionID: "shuffle",
		},
	}}, Context{}, 80)
	if len(r.ActionHits) != 1 {
		t.Fatalf("ActionHits = %d, want the section's button", len(r.ActionHits))
	}
	h := r.ActionHits[0]
	if h.BlockID != "sec1" || h.ActionID != "shuffle" {
		t.Errorf("hit = %s/%s, want sec1/shuffle", h.BlockID, h.ActionID)
	}
	if h.RowStart < 0 || h.RowStart >= len(r.Lines) {
		t.Fatalf("hit row = %d, outside %d lines", h.RowStart, len(r.Lines))
	}
	line := ansi.Strip(r.Lines[h.RowStart])
	if w := lipgloss.Width(line); h.ColStart >= w || h.ColEnd > w {
		t.Errorf("hit cols = %d..%d, outside a %d-column line", h.ColStart, h.ColEnd, w)
	}
}

// An input block draws read-only: its label, the value or placeholder,
// and its hint, never the unsupported marker.
// Every row an input block draws must fit the width the caller counts,
// even without a wrap function or for a long select placeholder.
func TestRenderInputBlockFitsRowsToWidth(t *testing.T) {
	long := strings.Repeat("x", 80)
	for _, kind := range []string{"static_select", "plain_text_input"} {
		r := Render([]Block{InputBlock{
			Label: "Field", Placeholder: long, Hint: long, ElementKind: kind,
		}}, Context{}, 20)
		for i, line := range r.Lines {
			if w := lipgloss.Width(line); w > 20 {
				t.Errorf("%s line %d is %d columns wide, want <= 20: %q", kind, i, w, ansi.Strip(line))
			}
		}
	}
}

func TestRenderInputBlockReadOnly(t *testing.T) {
	r := Render([]Block{InputBlock{
		Label:       "Justification",
		Placeholder: "Say why",
		Hint:        "Optional suggestions only",
		ElementKind: "plain_text_input",
	}}, Context{WrapText: func(s string, w int) string { return s }}, 60)
	plain := ansi.Strip(strings.Join(r.Lines, "\n"))
	for _, want := range []string{"Justification", "Say why", "Optional suggestions only"} {
		if !strings.Contains(plain, want) {
			t.Errorf("input block missing %q: %q", want, plain)
		}
	}
	if strings.Contains(plain, "unsupported") {
		t.Errorf("input block rendered as unsupported: %q", plain)
	}
}

func TestRenderInputBlockShowsValueOverPlaceholder(t *testing.T) {
	r := Render([]Block{InputBlock{
		Label: "Justification", Value: "security bugs", Placeholder: "Say why",
		ElementKind: "plain_text_input",
	}}, Context{}, 60)
	plain := ansi.Strip(strings.Join(r.Lines, "\n"))
	if !strings.Contains(plain, "security bugs") || strings.Contains(plain, "Say why") {
		t.Errorf("value/placeholder rendering = %q", plain)
	}
}

func TestRenderActionsBlockRecordsButtonHits(t *testing.T) {
	r := Render([]Block{ActionsBlock{
		BlockID: "acts",
		Elements: []ActionElement{
			{Kind: "button", Label: "Approve", ActionID: "approve"},
			{Kind: "button", Label: "Deny", ActionID: "deny"},
		},
	}}, Context{}, 80)
	if len(r.ActionHits) != 2 {
		t.Fatalf("ActionHits = %d, want 2", len(r.ActionHits))
	}
	for i, want := range []string{"approve", "deny"} {
		h := r.ActionHits[i]
		if h.BlockID != "acts" || h.ActionID != want {
			t.Errorf("hit %d = block %q action %q, want acts/%s", i, h.BlockID, h.ActionID, want)
		}
		if h.RowStart < 0 || h.RowStart >= len(r.Lines) {
			t.Errorf("hit %d row = %d, outside %d lines", i, h.RowStart, len(r.Lines))
			continue
		}
		if w := lipgloss.Width(r.Lines[h.RowStart]); h.ColStart >= w || h.ColEnd > w {
			t.Errorf("hit %d cols = %d..%d, outside a %d-column line", i, h.ColStart, h.ColEnd, w)
		}
	}
}

func TestRenderActionsBlockWrapsAtWidth(t *testing.T) {
	// Three buttons of "[ Long Button Name ]" (~20 cols each) at
	// width 30 must wrap.
	r := Render([]Block{ActionsBlock{
		Elements: []ActionElement{
			{Kind: "button", Label: "Long Button Name"},
			{Kind: "button", Label: "Long Button Name"},
			{Kind: "button", Label: "Long Button Name"},
		},
	}}, Context{}, 30)
	if r.Height < 2 {
		t.Errorf("Height = %d, want >= 2 (wrapped)", r.Height)
	}
}

// A single control wider than the row cannot wrap onto a row of its
// own; it must be shortened, or it runs past the pane.
func TestRenderActionsBlockTruncatesControlWiderThanRow(t *testing.T) {
	const width = 12
	r := Render([]Block{ActionsBlock{
		Elements: []ActionElement{
			{Kind: "button", Label: "Don't Show Again"},
			{Kind: "button", Label: "OK"},
		},
	}}, Context{}, width)
	for i, line := range r.Lines {
		if w := lipgloss.Width(line); w > width {
			t.Errorf("line %d is %d cols wide, want <= %d: %q", i, w, width, ansi.Strip(line))
		}
	}
	if plain := ansi.Strip(strings.Join(r.Lines, "\n")); !strings.Contains(plain, "[ Don't") || !strings.Contains(plain, "…") {
		t.Errorf("want the wide button shortened with an ellipsis, got %q", plain)
	}
}

func TestRenderActionsBlockMixedKinds(t *testing.T) {
	r := Render([]Block{ActionsBlock{
		Elements: []ActionElement{
			{Kind: "button", Label: "Go"},
			{Kind: "static_select", Label: "env"},
			{Kind: "datepicker", Label: "2026-01-01"},
		},
	}}, Context{}, 80)
	plain := ansi.Strip(strings.Join(r.Lines, "\n"))
	if !strings.Contains(plain, "[ Go ]") {
		t.Errorf("missing button: %q", plain)
	}
	if !strings.Contains(plain, "env ▾") {
		t.Errorf("missing select: %q", plain)
	}
	if !strings.Contains(plain, "📅") {
		t.Errorf("missing datepicker: %q", plain)
	}
}

func TestRenderImageBlockNoFetcherFallsBackToTextLink(t *testing.T) {
	r := Render([]Block{ImageBlock{
		URL:   "https://example.com/chart.png",
		Title: "Q3 chart",
		Alt:   "chart",
	}}, Context{}, 80)
	plain := ansi.Strip(strings.Join(r.Lines, "\n"))
	if !strings.Contains(plain, "https://example.com/chart.png") {
		t.Errorf("expected URL in fallback, got %q", plain)
	}
	if !strings.Contains(plain, "[image]") {
		t.Errorf("expected '[image]' marker in fallback, got %q", plain)
	}
}

func TestRenderImageBlockShowsTitleAboveFallback(t *testing.T) {
	r := Render([]Block{ImageBlock{
		URL:   "https://example.com/x.png",
		Title: "Q3 Metrics",
	}}, Context{}, 80)
	plain := ansi.Strip(strings.Join(r.Lines, "\n"))
	if !strings.Contains(plain, "Q3 Metrics") {
		t.Errorf("expected title %q in %q", "Q3 Metrics", plain)
	}
}

func TestRenderSectionImageAccessoryNoFetcherFallback(t *testing.T) {
	ctx := Context{
		RenderText: func(s string, _ map[string]string) string { return s },
		WrapText:   func(s string, _ int) string { return s },
	}
	r := Render([]Block{SectionBlock{
		Text:      "Service status",
		Accessory: ImageAccessory{URL: "https://example.com/logo.png", AltText: "logo"},
	}}, ctx, 80)
	plain := ansi.Strip(strings.Join(r.Lines, "\n"))
	if !strings.Contains(plain, "Service status") {
		t.Errorf("missing body: %q", plain)
	}
	if !strings.Contains(plain, "[image: logo]") {
		t.Errorf("expected '[image: logo]' fallback, got %q", plain)
	}
}

func TestRenderSectionImageAccessoryEmptyAltUsesGenericLabel(t *testing.T) {
	ctx := Context{
		RenderText: func(s string, _ map[string]string) string { return s },
		WrapText:   func(s string, _ int) string { return s },
	}
	r := Render([]Block{SectionBlock{
		Text:      "Body",
		Accessory: ImageAccessory{URL: "https://example.com/x.png"},
	}}, ctx, 80)
	plain := ansi.Strip(strings.Join(r.Lines, "\n"))
	if !strings.Contains(plain, "[image: image]") && !strings.Contains(plain, "[image]") {
		t.Errorf("expected fallback with default alt, got %q", plain)
	}
}

// Actions-block buttons record their footprints, so a host can make
// them clickable (the app Home tab does).
func TestRenderActionsRecordsHits(t *testing.T) {
	r := Render([]Block{
		SectionBlock{Text: "hi"},
		ActionsBlock{BlockID: "b1", Elements: []ActionElement{
			{Kind: "button", Label: "A", ActionID: "a"},
			{Kind: "button", Label: "B", ActionID: "b"},
		}},
	}, Context{}, 40)

	if len(r.ActionHits) != 2 {
		t.Fatalf("action hits = %d, want 2", len(r.ActionHits))
	}
	a, b := r.ActionHits[0], r.ActionHits[1]
	if a.BlockID != "b1" || a.ActionID != "a" || a.RowStart != 1 || a.ColStart != 0 || a.ColEnd != 5 {
		t.Errorf("first hit = %+v, want b1/a row 1 cols 0..5", a)
	}
	if b.BlockID != "b1" || b.ActionID != "b" || b.RowStart != 1 || b.ColStart != 7 || b.ColEnd != 12 {
		t.Errorf("second hit = %+v, want b1/b row 1 cols 7..12", b)
	}
}

// A legacy attachment passes -1: its synthesized actions block is not in
// the caller's block slice, so no hits are recorded.
func TestRenderLegacyActionsRecordNoHits(t *testing.T) {
	r := RenderLegacy([]LegacyAttachment{{
		Actions: []LegacyAction{{Name: "a", Text: "A", Type: "button"}},
	}}, Context{}, 40)
	if len(r.ActionHits) != 0 {
		t.Errorf("legacy action hits = %+v, want none", r.ActionHits)
	}
}

// A task card renders its status, title, details and output instead of
// the unsupported-block placeholder. This is the block an AI agent
// posts while it is working, and the message it came in is transient.
func TestRender_TaskCard(t *testing.T) {
	tc := &slack.TaskCardBlock{
		Type:   "task_card",
		TaskID: "task_1",
		Title:  "Fetching weather data",
		Status: slack.TaskCardStatusInProgress,
		Output: &slack.RichTextBlock{Elements: []slack.RichTextElement{
			&slack.RichTextSection{Elements: []slack.RichTextSectionElement{&slack.RichTextSectionTextElement{Text: "Found weather data for Chicago from 2 sources"}}},
		}},
	}
	r := Render(Parse(slack.Blocks{BlockSet: []slack.Block{tc}}), Context{}, 50)
	plain := ansi.Strip(strings.Join(r.Lines, "\n"))
	for _, want := range []string{"◐", "Fetching weather data", "Found weather data for Chicago from"} {
		if !strings.Contains(plain, want) {
			t.Errorf("rendered task card lacks %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "unsupported block") {
		t.Errorf("task card rendered as unsupported:\n%s", plain)
	}

	done := &slack.TaskCardBlock{Type: "task_card", TaskID: "t", Title: "Summarized the thread", Status: slack.TaskCardStatusComplete}
	d := Render(Parse(slack.Blocks{BlockSet: []slack.Block{done}}), Context{}, 50)
	if plain := ansi.Strip(strings.Join(d.Lines, "\n")); !strings.Contains(plain, "✓ Summarized the thread") {
		t.Errorf("completed task card:\n%s", plain)
	}
}
