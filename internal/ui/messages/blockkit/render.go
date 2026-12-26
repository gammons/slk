// Package blockkit render.go: top-level Render dispatch and the
// renderers for divider/header/unsupported blocks.
package blockkit

import (
	"image"
	"strings"

	"github.com/slack-go/slack"

	"charm.land/lipgloss/v2"

	"github.com/charmbracelet/x/ansi"
	"github.com/gammons/slk/internal/bubbles/buttonrow"
	imgpkg "github.com/gammons/slk/internal/image"
	"github.com/gammons/slk/internal/ui/styles"
)

// narrowBreakpoint is the width below which renderers collapse
// side-by-side layouts (section accessory, fields grid) to stacked
// single-column equivalents.
const narrowBreakpoint = 60

// Render produces a RenderResult for a slice of blocks at the given
// content width. Width is the available content width AFTER the
// caller has subtracted avatar gutter and border columns.
//
// The rich_text and table blocks the host draws in the message body
// (BodyBlocks) are skipped; every other one is drawn here, in its
// place among the other blocks.
func Render(blocks []Block, ctx Context, width int) RenderResult {
	return render(blocks, ctx, width, BodyBlocks(blocks))
}

// HostBody reports whether the host draws a message body row for
// blocks: they start with a non-empty rich_text or table block (see
// BodyBlocks), or they render nothing in place of the body
// (RendersBody), so the text fallback keeps its row.
func HostBody(blocks []Block) bool {
	for _, b := range blocks {
		if !bodyBlock(b) {
			break
		}
		if hasContent(b) {
			return true
		}
	}
	return !RendersBody(blocks)
}

// BodyBlocks reports, for each block, whether the host draws it in the
// message body row rather than Render drawing it in place. The body
// takes the leading run of rich_text and table blocks, and only when
// the host draws a body (HostBody). The body is drawn above every
// other block, so a rich_text or table block after the first other
// block (a section, say) is drawn in place to keep its order. The body
// and Render both read this, so each block is drawn exactly once.
func BodyBlocks(blocks []Block) []bool {
	in := make([]bool, len(blocks))
	if !HostBody(blocks) {
		return in
	}
	for i, b := range blocks {
		if !bodyBlock(b) {
			break
		}
		in[i] = true
	}
	return in
}

// bodyBlock reports whether b is a kind the message body can draw.
func bodyBlock(b Block) bool {
	switch b.(type) {
	case RichTextBlock, TableBlock:
		return true
	}
	return false
}

// hasContent reports whether a rich_text or table block draws anything.
func hasContent(b Block) bool {
	switch v := b.(type) {
	case RichTextBlock:
		return RichTextToMrkdwn(v) != ""
	case TableBlock:
		return TableToText(v) != ""
	}
	return false
}

// render is Render with the body decision made by the caller: the
// blocks marked in inBody are left to the host body. Blocks nested in a
// legacy attachment have no host body, so their caller passes nil:
// every table is drawn here and rich_text is left to the attachment's
// text (legacyAttachmentText).
func render(blocks []Block, ctx Context, width int, inBody []bool) RenderResult {
	if len(blocks) == 0 || width <= 0 {
		return RenderResult{}
	}
	var out RenderResult
	for i, b := range blocks {
		if inBody != nil && inBody[i] {
			continue
		}
		switch v := b.(type) {
		case TableBlock:
			appendTable(&out, v, ctx, width)
			continue
		case RichTextBlock:
			if inBody != nil {
				if s := RichTextToMrkdwn(v); s != "" {
					if ctx.RenderBody != nil {
						out.Lines = append(out.Lines, strings.Split(ctx.RenderBody(s, width), "\n")...)
					} else {
						out.Lines = append(out.Lines, renderTextLines(s, ctx, width)...)
					}
				}
			}
			continue
		}
		appendBlock(&out, b, ctx, width, true)
	}
	out.Height = len(out.Lines)
	return out
}

// RendersBody reports whether blocks render content in place of the
// message text fallback. A non-empty rich_text or table block counts:
// HostBody asks only once the body holds none, so Render draws it in
// place. UnknownBlock renders only a compatibility marker, and a lone
// DividerBlock does not carry the author's body; none suppress text.
// Empty blocks likewise preserve the fallback rather than blanking the
// message.
//
// Keep this switch aligned with appendBlock below.
func RendersBody(blocks []Block) bool {
	for _, b := range blocks {
		switch v := b.(type) {
		case SectionBlock:
			if v.Text != "" || len(v.Fields) > 0 || v.Accessory != nil {
				return true
			}
		case HeaderBlock:
			if v.Text != "" {
				return true
			}
		case ContextBlock:
			if len(v.Elements) > 0 {
				return true
			}
		case ImageBlock:
			if v.URL != "" {
				return true
			}
		case ActionsBlock:
			if len(v.Elements) > 0 {
				return true
			}
		case InputBlock:
			if v.Label != "" || v.Placeholder != "" || v.Value != "" {
				return true
			}
		case RichTextBlock, TableBlock:
			if hasContent(v) {
				return true
			}
		}
	}
	return false
}

// appendBlock dispatches one block to its renderer and appends the
// result onto out. Per-block renderers MUST produce lines that each
// consume <= width display columns.
func appendBlock(out *RenderResult, b Block, ctx Context, width int, recordHits bool) {
	switch v := b.(type) {
	case DividerBlock:
		out.Lines = append(out.Lines, renderDivider(width))
	case HeaderBlock:
		text := v.Text
		if ctx.RenderPlainText != nil {
			text = ctx.RenderPlainText(text)
		}
		out.Lines = append(out.Lines, renderHeader(text, width))
	case SectionBlock:
		appendSection(out, v, ctx, width, recordHits)
	case ContextBlock:
		appendContext(out, v, ctx, width)
	case ActionsBlock:
		appendActions(out, v, ctx, width, recordHits)
	case InputBlock:
		appendInput(out, v, ctx, width)
	case ImageBlock:
		appendImageBlock(out, v, ctx, width)
	case TaskCardBlock:
		appendTaskCard(out, v, ctx, width)
		return
	case RichTextBlock, TableBlock:
		// render decides these: the host body draws the leading ones
		// (BodyBlocks) and render draws the rest in place.
		return
	case UnknownBlock:
		out.Lines = append(out.Lines, renderUnsupported(v.Type, width))
	default:
		// Other block types (Context, Image, Actions) are added by
		// later tasks; for now, render them as unsupported so the
		// package is total even mid-implementation.
		out.Lines = append(out.Lines, renderUnsupported(blockType(v), width))
	}
}

// appendTaskCard draws an AI agent's working step: a status glyph and
// the title on one line, then the details and the output as wrapped
// mrkdwn. The card is transient (agents replace it when a step
// finishes), so nothing here is interactive.
// TaskCardText is the card's details and output as mrkdwn, for a host
// that collects links from the card's rich text (its sources can appear
// only there).
func TaskCardText(t TaskCardBlock) string {
	mrkdwn := ""
	if len(t.Details) > 0 {
		mrkdwn += RichTextToMrkdwn(RichTextBlock{Elements: t.Details})
	}
	if len(t.Output) > 0 {
		if mrkdwn != "" {
			mrkdwn += "\n"
		}
		mrkdwn += RichTextToMrkdwn(RichTextBlock{Elements: t.Output})
	}
	return mrkdwn
}

func appendTaskCard(out *RenderResult, t TaskCardBlock, ctx Context, width int) {
	glyph := "○"
	switch t.Status {
	case "in_progress":
		glyph = "◐"
	case "complete":
		glyph = "✓"
	case "error":
		glyph = "⚠"
	}
	title := t.Title
	renderPart := func(elements []slack.RichTextElement) {
		if len(elements) == 0 {
			return
		}
		mrkdwn := RichTextToMrkdwn(RichTextBlock{Elements: elements})
		if mrkdwn == "" {
			return
		}
		var text string
		if ctx.RenderText != nil {
			text = ctx.RenderText(mrkdwn, ctx.UserNames)
		} else {
			text = mrkdwn
		}
		if ctx.WrapText != nil {
			text = ctx.WrapText(text, width-2)
		}
		for _, line := range strings.Split(text, "\n") {
			out.Lines = append(out.Lines, mutedStyle().Width(width).Render("  "+line))
		}
	}
	if title == "" {
		// hide_title, or an empty title: the details stand in for the
		// title line, rendered (wrapped) rather than truncated.
		renderPart(t.Details)
	} else {
		out.Lines = append(out.Lines, fitFallbackLine(width, glyph+" "+title))
		renderPart(t.Details)
	}
	renderPart(t.Output)
}

func appendSection(out *RenderResult, s SectionBlock, ctx Context, width int, recordHits bool) {
	bodyW := width
	var accessoryLines []string
	var accessoryW int
	var accessoryHit *HitRect           // populated for image accessories
	var accessorySxl map[int]SixelEntry // keyed at fetchOrPlaceholder's rowStart=0; translated after the layout decision below
	var accessoryAction *ActionHit      // populated for pressable button accessories

	switch acc := s.Accessory.(type) {
	case LabelAccessory:
		label := renderControlLabel(acc.Kind, acc.Label, ctx.RenderPlainText)
		accessoryW = lipgloss.Width(label)
		accessoryLines = []string{label}
		out.Interactive = true
		if recordHits && acc.ActionID != "" {
			accessoryAction = &ActionHit{BlockID: s.BlockID, ActionID: acc.ActionID}
		}
	case ImageAccessory:
		const accRows, accCols = 4, 8
		if ctx.Fetcher == nil || ctx.Protocol == imgpkg.ProtoOff {
			label := mutedStyle().Render(fitFallbackLine(width,
				"[image: "+fallbackAlt(acc.AltText)+"]", "[image]"))
			accessoryW = lipgloss.Width(label)
			accessoryLines = []string{label}
		} else {
			target := image.Pt(accCols, accRows)
			lines, flushes, sxl, hit, ok := fetchOrPlaceholder(acc.URL, target, ctx, 0)
			if ok {
				accessoryLines = lines
				accessoryW = accCols
				out.Flushes = append(out.Flushes, flushes...)
				accessorySxl = sxl
				h := hit // copy
				accessoryHit = &h
			} else {
				alt := fallbackAlt(acc.AltText)
				held := ctx.Policy.Decide(acc.URL) == imgpkg.Ask
				if held {
					alt += " · not loaded"
				}
				// Fitted to the section's width: a stacked accessory is
				// appended as its own counted row, so an over-wide
				// label would desync every row below it. See
				// fitFallbackLine.
				forms := []string{"[image: " + alt + "]", "[image]"}
				if held {
					forms = []string{"[image: " + alt + "]", "[not loaded · I]", "[I]"}
				}
				label := mutedStyle().Render(fitFallbackLine(width, forms...))
				accessoryW = lipgloss.Width(label)
				accessoryLines = []string{label}
			}
		}
	}

	// Width-budget logic: at narrow widths or when accessory is too
	// wide for side-by-side, stack the accessory below the body.
	sideBySide := accessoryW > 0 && width >= narrowBreakpoint
	if sideBySide {
		candidate := width - accessoryW - 2
		if candidate < 10 {
			sideBySide = false
		} else {
			bodyW = candidate
		}
	}

	// Body text.
	var bodyLines []string
	if s.Text != "" {
		bodyLines = renderTextLines(s.Text, ctx, bodyW)
	}

	startRow := len(out.Lines)
	if sideBySide {
		out.Lines = append(out.Lines, joinSideBySide(bodyLines, accessoryLines, bodyW, 2)...)
	} else {
		out.Lines = append(out.Lines, bodyLines...)
		if len(accessoryLines) > 0 {
			out.Lines = append(out.Lines, accessoryLines...)
		}
	}

	// Adjust accessory hit rect to absolute coordinates within out.Lines.
	if accessoryHit != nil {
		if sideBySide {
			accessoryHit.RowStart = startRow
			accessoryHit.RowEnd = startRow + len(accessoryLines)
			accessoryHit.ColStart = bodyW + 2
			accessoryHit.ColEnd = bodyW + 2 + accessoryW
		} else {
			// Stacked: accessory rows live below the body rows.
			accessoryHit.RowStart = startRow + len(bodyLines)
			accessoryHit.RowEnd = accessoryHit.RowStart + len(accessoryLines)
			accessoryHit.ColStart = 0
			accessoryHit.ColEnd = accessoryW
		}
		out.Hits = append(out.Hits, *accessoryHit)
	}

	// A button accessory has the same footprint and the same layout
	// translation as an image accessory.
	if accessoryAction != nil {
		if sideBySide {
			accessoryAction.RowStart = startRow
			accessoryAction.RowEnd = startRow + len(accessoryLines)
			accessoryAction.ColStart = bodyW + 2
			accessoryAction.ColEnd = bodyW + 2 + accessoryW
		} else {
			accessoryAction.RowStart = startRow + len(bodyLines)
			accessoryAction.RowEnd = accessoryAction.RowStart + len(accessoryLines)
			accessoryAction.ColStart = 0
			accessoryAction.ColEnd = accessoryW
		}
		out.ActionHits = append(out.ActionHits, *accessoryAction)
	}

	// The accessory's sixel placement gets the same translation as its
	// hit: fetchOrPlaceholder keyed it at row 0 because the section's
	// layout is not known until here. The fallback rows stay bare -
	// Col alone says where the image sits, and every place that
	// splices a fallback grafts it at Col over the row's own body
	// text, so a partially visible accessory keeps the text beside it.
	if accessorySxl != nil {
		if out.SixelRows == nil {
			out.SixelRows = map[int]SixelEntry{}
		}
		for k, v := range accessorySxl {
			row := startRow + k
			if sideBySide {
				v.Col = bodyW + 2
			} else {
				row = startRow + len(bodyLines) + k
				v.Col = 0
			}
			out.SixelRows[row] = v
		}
	}

	if len(s.Fields) > 0 {
		out.Lines = append(out.Lines, renderFieldsGrid(s.Fields, ctx, width)...)
	}
}

// fallbackAlt returns alt or "image" if alt is empty.
func fallbackAlt(alt string) string {
	if alt == "" {
		return "image"
	}
	return alt
}

func appendContext(out *RenderResult, c ContextBlock, ctx Context, width int) {
	if len(c.Elements) == 0 {
		return
	}
	var parts []string
	for _, e := range c.Elements {
		switch {
		case e.ImageURL != "":
			alt := e.AltText
			if alt == "" {
				alt = "image"
			}
			parts = append(parts, "["+alt+"]")
		case e.Text != "":
			rendered := e.Text
			if ctx.RenderText != nil {
				rendered = ctx.RenderText(e.Text, ctx.UserNames)
			}
			parts = append(parts, rendered)
		}
	}
	combined := strings.Join(parts, " ")
	if ctx.WrapText != nil {
		combined = ctx.WrapText(combined, width)
	}
	for _, line := range strings.Split(combined, "\n") {
		out.Lines = append(out.Lines, mutedStyle().Render(line))
	}
}

// appendInput draws a Slack input block read-only: its label, the
// value the view carries or the placeholder the app would show, and its
// hint. Forms cannot be filled in yet, but the dialog must still be
// readable.
func appendInput(out *RenderResult, in InputBlock, ctx Context, width int) {
	label := in.Label
	if label == "" {
		label = "Input"
	}
	if in.Optional {
		label += " (optional)"
	}
	// The field's row, for a host that keeps the edited field in view.
	out.InputRows = append(out.InputRows, len(out.Lines))
	out.Lines = append(out.Lines, fieldLabelStyle().Render(truncateToWidth(label, width)))

	text, style := in.Value, lipgloss.NewStyle().
		Foreground(styles.TextPrimary).Background(styles.Background)
	if text == "" {
		text = in.Placeholder
		style = mutedStyle().Italic(true)
	}
	switch in.ElementKind {
	case "", "plain_text_input", "unknown":
		if text == "" {
			text = "—"
		}
		body := text
		if ctx.WrapText != nil {
			body = ctx.WrapText(text, max(1, width-2))
		}
		rows := strings.Split(body, "\n")
		bar := controlStyle().Render("▌ ")
		out.Lines = append(out.Lines, fitFallbackLine(width, bar+style.Render(rows[0])))
		for _, row := range rows[1:] {
			out.Lines = append(out.Lines, fitFallbackLine(width, "  "+style.Render(row)))
		}
	default:
		out.Lines = append(out.Lines, fitFallbackLine(width,
			renderControlLabel(in.ElementKind, text, ctx.RenderPlainText)))
	}
	if in.Hint != "" {
		hint := in.Hint
		if ctx.WrapText != nil {
			hint = ctx.WrapText(hint, width)
		}
		for _, row := range strings.Split(hint, "\n") {
			out.Lines = append(out.Lines, fitFallbackLine(width, mutedStyle().Render(row)))
		}
	}
}

func appendActions(out *RenderResult, a ActionsBlock, ctx Context, width int, recordHits bool) {
	if len(a.Elements) == 0 {
		return
	}
	out.Interactive = true

	const gapW = 2
	labels := make([]string, len(a.Elements))
	for i, el := range a.Elements {
		labels[i] = renderControlLabel(el.Kind, el.Label, ctx.RenderPlainText)
	}
	placed := buttonrow.Layout(labels, width, gapW)
	if recordHits {
		// The caller can press what it sees: record each element's
		// footprint in Lines coordinates. Legacy attachments pass
		// false (their block is synthesized, and its host does not
		// press it).
		rowStart := len(out.Lines)
		for _, p := range placed {
			out.ActionHits = append(out.ActionHits, ActionHit{
				BlockID: a.BlockID, ActionID: a.Elements[p.Index].ActionID,
				RowStart: rowStart + p.Row, RowEnd: rowStart + p.Row + 1,
				ColStart: p.Col, ColEnd: p.Col + p.Width,
			})
		}
	}
	out.Lines = append(out.Lines, buttonrow.Rows(placed, gapW)...)
}

// appendImageBlock renders a Slack image block: an optional bold
// title line followed by either an inline image (kitty/sixel/half-
// block) or, when image rendering is unavailable, a single OSC-8
// hyperlinked "[image] <url>" fallback line.
func appendImageBlock(out *RenderResult, b ImageBlock, ctx Context, width int) {
	// Title (if any) renders as a small bold line above the image.
	if b.Title != "" {
		titleStyle := lipgloss.NewStyle().Bold(true).
			Foreground(styles.Primary).
			Background(styles.Background)
		title := b.Title
		if lipgloss.Width(title) > width {
			title = truncateToWidth(title, width)
		}
		out.Lines = append(out.Lines, titleStyle.Render(title))
	}

	// If we can't render images at all, emit the fallback link.
	if ctx.Fetcher == nil || ctx.Protocol == imgpkg.ProtoOff {
		out.Lines = append(out.Lines, renderImageFallback(b.URL, width))
		return
	}

	// Compute target cell dims. Without a thumb ladder we use the
	// declared image_width/image_height when present, falling back
	// to a reasonable default aspect.
	target := computeBlockImageTarget(b, ctx, width)
	if target.X <= 0 || target.Y <= 0 {
		out.Lines = append(out.Lines, renderImageFallback(b.URL, width))
		return
	}

	rowStart := len(out.Lines)
	lines, flushes, sxlMap, hit, ok := fetchOrPlaceholder(b.URL, target, ctx, rowStart)
	if !ok {
		out.Lines = append(out.Lines, imageFallback(ctx, b.URL, width))
		return
	}
	out.Lines = append(out.Lines, lines...)
	out.Flushes = append(out.Flushes, flushes...)
	if sxlMap != nil {
		if out.SixelRows == nil {
			out.SixelRows = map[int]SixelEntry{}
		}
		for k, v := range sxlMap {
			out.SixelRows[k] = v
		}
	}
	if hit.RowEnd > hit.RowStart {
		out.Hits = append(out.Hits, hit)
	}
}

// renderControlLabel produces a muted, non-interactive label for a
// section accessory or actions element. The shape depends on the
// element kind. Used by both Task 7 (accessories) and Task 9
// (actions block elements).
func renderControlLabel(kind, label string, renderPlainText func(string) string) string {
	if label != "" && renderPlainText != nil {
		label = renderPlainText(label)
	}
	switch kind {
	case "button", "workflow_button":
		text := label
		if text == "" {
			text = "Button"
		}
		return controlStyle().Render("[ " + text + " ]")
	case "static_select", "multi_select":
		text := label
		if text == "" {
			text = "Select"
		}
		return controlStyle().Render(text + " ▾")
	case "overflow":
		return controlStyle().Render("⋯")
	case "datepicker":
		text := label
		if text == "" {
			text = "Pick date"
		}
		return controlStyle().Render("📅 " + text)
	case "timepicker":
		text := label
		if text == "" {
			text = "Pick time"
		}
		return controlStyle().Render("🕒 " + text)
	case "radio_buttons":
		return controlStyle().Render("◯ Options")
	case "checkboxes":
		return controlStyle().Render("☐ Options")
	default:
		return controlStyle().Render("[ control ]")
	}
}

// renderTextLines runs text through Context.RenderText then wraps it
// to width via Context.WrapText, then splits on newline.
func renderTextLines(text string, ctx Context, width int) []string {
	rendered := text
	if ctx.RenderText != nil {
		rendered = ctx.RenderText(text, ctx.UserNames)
	}
	if ctx.WrapText != nil {
		rendered = ctx.WrapText(rendered, width)
	}
	return strings.Split(rendered, "\n")
}

// renderFieldsGrid lays fields out 2-up at width >= narrowBreakpoint,
// stacked otherwise. Each cell is wrapped to its column width.
func renderFieldsGrid(fields []string, ctx Context, width int) []string {
	if width < narrowBreakpoint {
		// Stacked: each field becomes its own block.
		var out []string
		for i, f := range fields {
			if i > 0 {
				out = append(out, "")
			}
			out = append(out, renderTextLines(f, ctx, width)...)
		}
		return out
	}
	// Two-column grid. Gutter is 2 cols.
	gutter := 2
	colW := (width - gutter) / 2
	if colW < 1 {
		colW = 1
	}
	var rows []string
	for i := 0; i < len(fields); i += 2 {
		left := renderTextLines(fields[i], ctx, colW)
		var right []string
		if i+1 < len(fields) {
			right = renderTextLines(fields[i+1], ctx, colW)
		}
		rows = append(rows, joinSideBySide(left, right, colW, gutter)...)
	}
	return rows
}

// joinSideBySide places `right` to the right of `left`, padding both
// to colW so the resulting rows are width-aligned. Shorter side is
// padded with blank lines to match the taller side's height.
func joinSideBySide(left, right []string, colW, gutter int) []string {
	height := len(left)
	if len(right) > height {
		height = len(right)
	}
	gap := strings.Repeat(" ", gutter)
	out := make([]string, 0, height)
	for i := 0; i < height; i++ {
		var l, r string
		if i < len(left) {
			l = left[i]
		}
		if i < len(right) {
			r = right[i]
		}
		out = append(out, padRight(l, colW)+gap+padRight(r, colW))
	}
	return out
}

// padRight returns s right-padded with spaces to display width w.
// If s already meets or exceeds w, returns s unchanged.
func padRight(s string, w int) string {
	cur := lipgloss.Width(s)
	if cur >= w {
		return s
	}
	return s + strings.Repeat(" ", w-cur)
}

func renderDivider(width int) string {
	return dividerStyle().Render(strings.Repeat("─", width))
}

func renderHeader(text string, width int) string {
	if text == "" {
		return ""
	}
	if lipgloss.Width(text) > width {
		text = truncateToWidth(text, width)
	}
	return headerStyle().Render(text)
}

func renderUnsupported(typeName string, width int) string {
	label := "[unsupported block: " + typeName + "]"
	if lipgloss.Width(label) > width {
		label = truncateToWidth(label, width)
	}
	return mutedStyle().Render(label)
}

// truncateToWidth clips to display columns without breaking ANSI escapes or
// graphemes. If truncation occurs, the last visible column is replaced with '…'.
func truncateToWidth(s string, width int) string {
	if width <= 0 {
		return ""
	}
	return ansi.Truncate(s, width, "…")
}
