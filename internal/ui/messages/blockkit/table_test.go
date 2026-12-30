package blockkit

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/slack-go/slack"

	"github.com/gammons/slk/internal/emoji"
)

func cell(s string) slack.TableCell {
	return slack.NewTableRichTextCell(slack.NewRichTextSection(slack.NewRichTextSectionTextElement(s, nil)))
}

func TestParseTable(t *testing.T) {
	in := &slack.TableBlock{
		Type: slack.MBTTable,
		Rows: [][]slack.TableCell{{cell("ε"), cell("Coverage")}, {cell("0.19"), nil}},
		ColumnSettings: []slack.ColumnSetting{
			{Align: slack.ColumnAlignmentLeft}, {Align: slack.ColumnAlignmentRight},
		},
	}
	got := Parse(slack.Blocks{BlockSet: []slack.Block{in}})
	tb, ok := got[0].(TableBlock)
	if !ok {
		t.Fatalf("parsed %T, want TableBlock", got[0])
	}
	if len(tb.Rows) != 2 || tb.Rows[0][0] != "ε" || tb.Rows[1][1] != "" {
		t.Errorf("rows = %q", tb.Rows)
	}
	if len(tb.Align) != 2 || tb.Align[1] != "right" {
		t.Errorf("align = %q", tb.Align)
	}
}

// Slack sends a table cell as rich_text, raw_text, raw_number or null,
// and bots often use raw_text for every cell. A raw_number cell shows
// its text, or its value when it has none. Whitespace in a raw cell
// collapses to one space, as RichTextToPlain does for rich_text.
func TestParseTable_CellTypes(t *testing.T) {
	const in = `[{"type":"table","rows":[
		[{"type":"raw_text","text":"Region"},{"type":"raw_text","text":"Units"},
		 {"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"Note","style":{"bold":true}}]}]}],
		[{"type":"raw_text","text":"North\nAmerica"},{"type":"raw_number","value":1250,"text":"1,250\t"},null],
		[null,{"type":"raw_number","value":1500000},{"type":"raw_text","text":"+4%"}]]}]`
	var blocks slack.Blocks
	if err := json.Unmarshal([]byte(in), &blocks); err != nil {
		t.Fatal(err)
	}
	tb, ok := Parse(blocks)[0].(TableBlock)
	if !ok {
		t.Fatalf("parsed %T, want TableBlock", Parse(blocks)[0])
	}
	want := [][]string{{"Region", "Units", "Note"}, {"North America", "1,250", ""}, {"", "1500000", "+4%"}}
	if !reflect.DeepEqual(tb.Rows, want) {
		t.Errorf("rows = %q, want %q", tb.Rows, want)
	}
}

func TestTableToText(t *testing.T) {
	tb := TableBlock{
		Rows:  [][]string{{"name", "n", "note"}, {"café", "1,025", "ok"}, {"日本", "7"}},
		Align: []string{"left", "right", "center"},
	}
	want := "" +
		"name │     n │ note\n" +
		"─────┼───────┼─────\n" +
		"café │ 1,025 │  ok\n" +
		"日本 │     7 │"
	if got := TableToText(tb); got != want {
		t.Errorf("TableToText =\n%s\nwant\n%s", got, want)
	}
	if got := TableToText(TableBlock{}); got != "" {
		t.Errorf("empty table = %q", got)
	}
	// A single row is a header with nothing under it: no rule.
	if got := TableToText(TableBlock{Rows: [][]string{{"a", "b"}}}); got != "a │ b" {
		t.Errorf("one-row table = %q", got)
	}
}

func TestRichTextToPlain(t *testing.T) {
	bold := &slack.RichTextSectionTextStyle{Bold: true}
	rt := RichTextBlock{Elements: []slack.RichTextElement{
		slack.NewRichTextSection(
			slack.NewRichTextSectionTextElement("bold", bold),
			slack.NewRichTextSectionTextElement(" and\nmore ", nil),
			slack.NewRichTextSectionLinkElement("https://x.example", "label", nil),
			slack.NewRichTextSectionTextElement(" ", nil),
			slack.NewRichTextSectionUserElement("U1", nil),
			slack.NewRichTextSectionTextElement(" ", nil),
			slack.NewRichTextSectionEmojiElement("tada", 0, nil),
		),
	}}
	if got, want := RichTextToPlain(rt), "bold and more label @U1 🎉"; got != want {
		t.Errorf("RichTextToPlain = %q, want %q", got, want)
	}
}

// Mentions a table cell cannot resolve show as plain @tokens and link
// mentions as their label, never as Slack's <!...> / <url|label> wire
// form, which TableToText would draw verbatim.
func TestRichTextToPlain_NoWireTokens(t *testing.T) {
	rt := RichTextBlock{Elements: []slack.RichTextElement{
		slack.NewRichTextSection(
			slack.NewRichTextSectionBroadcastElement("here"),
			slack.NewRichTextSectionTextElement(" ", nil),
			slack.NewRichTextSectionUserGroupElement("S1"),
			slack.NewRichTextSectionTextElement(" ", nil),
			slack.NewRichTextSectionTeamElement("T1", nil),
			slack.NewRichTextSectionTextElement(" ", nil),
			&slack.RichTextSectionMessageMentionElement{Type: slack.RTSEMessageMention, URL: "https://x.slack.com/archives/C1/p1", Text: "that thread"},
			slack.NewRichTextSectionTextElement(" ", nil),
			&slack.RichTextSectionAttachmentMentionElement{Type: slack.RTSEAttachmentMention, URL: "https://linear.app/x/1"},
		),
	}}
	if got, want := RichTextToPlain(rt), "@here @S1 @T1 that thread https://linear.app/x/1"; got != want {
		t.Errorf("RichTextToPlain = %q, want %q", got, want)
	}
}

// Emoji resolve to glyphs here, not later in the mrkdwn pass, so the
// width TableToText measures is the width drawn. A skin tone is
// dropped; a multi-codepoint glyph (❤️ is ❤ + VS16) keeps its shortcode,
// as in the message body.
func TestRichTextToPlain_Emoji(t *testing.T) {
	rt := RichTextBlock{Elements: []slack.RichTextElement{
		slack.NewRichTextSection(
			slack.NewRichTextSectionEmojiElement("white_check_mark", 0, nil),
			slack.NewRichTextSectionEmojiElement("+1", 3, nil),
			slack.NewRichTextSectionTextElement(" ", nil),
			slack.NewRichTextSectionEmojiElement("heart", 0, nil),
		),
	}}
	if got, want := RichTextToPlain(rt), "✅ 👍 :heart:"; got != want {
		t.Errorf("RichTextToPlain = %q, want %q", got, want)
	}
}

func TestRichTextToPlain_ListItemsAreSeparated(t *testing.T) {
	item := func(s string) slack.RichTextElement {
		return slack.NewRichTextSection(slack.NewRichTextSectionTextElement(s, nil))
	}
	list := slack.NewRichTextList(slack.RTEListBullet, 0, item("alpha"), item("beta"), item("gamma"))
	rt := RichTextBlock{Elements: []slack.RichTextElement{list}}
	if got, want := RichTextToPlain(rt), "alpha beta gamma"; got != want {
		t.Errorf("RichTextToPlain = %q, want %q", got, want)
	}
}

func TestTableToText_EmojiWidth(t *testing.T) {
	got := TableToText(TableBlock{Rows: [][]string{{"ok", "n"}, {"✅", "1"}, {"no", "2"}}})
	lines := strings.Split(got, "\n")
	want := ansi.StringWidth(lines[0][:strings.Index(lines[0], "│")])
	for _, l := range lines[2:] {
		if col := ansi.StringWidth(l[:strings.Index(l, "│")]); col != want {
			t.Errorf("│ at column %d in %q, want %d:\n%s", col, l, want, got)
		}
	}
}

func TestTableRendersNoBlockLines(t *testing.T) {
	out := Render([]Block{TableBlock{Rows: [][]string{{"a"}}}}, Context{}, 40)
	if len(out.Lines) != 0 {
		t.Errorf("table rendered %d block lines; it belongs to the message body", len(out.Lines))
	}
}

// When the other blocks render the body, the table is drawn among them,
// in block order, through Context.RenderCode.
func TestRender_TableInPlaceAmongBodyBlocks(t *testing.T) {
	blocks := []Block{
		HeaderBlock{Text: "Results"},
		TableBlock{Rows: [][]string{{"k", "v"}, {"a", "1"}}},
		SectionBlock{Text: "after"},
	}
	var gotWidth int
	ctx := Context{RenderCode: func(code string, width int) string {
		gotWidth = width
		return "<" + strings.ReplaceAll(code, "\n", ">\n<") + ">"
	}}
	out := Render(blocks, ctx, 30)
	text := ansi.Strip(strings.Join(out.Lines, "\n"))
	head, table, after := strings.Index(text, "Results"), strings.Index(text, "<k │ v>"), strings.Index(text, "after")
	if head < 0 || table < 0 || after < 0 || !(head < table && table < after) {
		t.Errorf("want header, table, section in order; got:\n%s", text)
	}
	if !strings.Contains(text, "<a │ 1>") {
		t.Errorf("table body row missing:\n%s", text)
	}
	if gotWidth != 30 {
		t.Errorf("RenderCode width = %d, want 30", gotWidth)
	}
}

// Without RenderCode the table is drawn plain, never wider than width.
func TestRender_TablePlainFallbackFitsWidth(t *testing.T) {
	blocks := []Block{
		SectionBlock{Text: "x"},
		TableBlock{Rows: [][]string{{"a long header cell", "another long one"}}},
	}
	out := Render(blocks, Context{}, 12)
	if !strings.Contains(strings.Join(out.Lines, ""), "a long") {
		t.Fatalf("table not drawn: %q", out.Lines)
	}
	for _, l := range out.Lines {
		if w := ansi.StringWidth(l); w > 12 {
			t.Errorf("line %q is %d columns, want <= 12", l, w)
		}
	}
}

// A legacy attachment has no message body to carry its nested blocks'
// tables, so the attachment draws them.
func TestRenderLegacy_NestedTable(t *testing.T) {
	att := LegacyAttachment{Blocks: []Block{TableBlock{Rows: [][]string{{"k", "v"}, {"a", "1"}}}}}
	out := RenderLegacy([]LegacyAttachment{att}, Context{}, 40)
	text := ansi.Strip(strings.Join(out.Lines, "\n"))
	if !strings.Contains(text, "k │ v") || !strings.Contains(text, "a │ 1") {
		t.Errorf("nested table missing:\n%s", text)
	}
}

// With emoji drawn as one-cell images, a table still draws its emoji as
// glyphs, so the columns must be measured by glyph width: every │ lines
// up with the header's.
func TestTableToText_EmojiAlignInImageMode(t *testing.T) {
	emoji.SetImageMode(true, 1)
	t.Cleanup(func() { emoji.SetImageMode(false, 2) })
	got := TableToText(TableBlock{Rows: [][]string{{"status", "note"}, {"✅ done", "x"}, {"🚀", "y"}}})
	lines := strings.Split(got, "\n")
	sep := func(line string) int {
		before, _, ok := strings.Cut(line, "│")
		if !ok {
			before, _, _ = strings.Cut(line, "┼")
		}
		return ansi.StringWidth(before)
	}
	want := sep(lines[0])
	for _, l := range lines[1:] {
		if c := sep(l); c != want {
			t.Errorf("separator at column %d in %q, want %d:\n%s", c, l, want, got)
		}
	}
}

// The body takes only the leading run of rich_text and tables, and only
// when the host draws one; everything after another block is drawn in
// place.
func TestBodyBlocks(t *testing.T) {
	rt := Parse(slack.Blocks{BlockSet: []slack.Block{slack.NewRichTextBlock("", slack.NewRichTextSection(slack.NewRichTextSectionTextElement("x", nil)))}})[0]
	tb := TableBlock{Rows: [][]string{{"a"}}}
	ctx := ContextBlock{Elements: []ContextElement{{Text: "footer"}}}
	sec := SectionBlock{Text: "s"}
	for name, c := range map[string]struct {
		blocks []Block
		want   []bool
	}{
		"rich_text, table, rich_text, context":    {[]Block{rt, tb, rt, ctx}, []bool{true, true, true, false}},
		"table, table, context, table":            {[]Block{tb, tb, ctx, tb}, []bool{true, true, false, false}},
		"rich_text, table, table, section, table": {[]Block{rt, tb, tb, sec, tb}, []bool{true, true, true, false, false}},
		"section, table, rich_text":               {[]Block{sec, tb, rt}, []bool{false, false, false}},
		"rich_text, section, rich_text, table":    {[]Block{rt, sec, rt, tb}, []bool{true, false, false, false}},
		"table only":                              {[]Block{tb}, []bool{true}},
	} {
		got := BodyBlocks(c.blocks)
		if len(got) != len(c.want) {
			t.Fatalf("%s: got %v, want %v", name, got, c.want)
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%s: got %v, want %v", name, got, c.want)
				break
			}
		}
	}
}
