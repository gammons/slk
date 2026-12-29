// Package appview is the UI model for a modal an app opened (a Slack
// "view"). Slack renders the dialog from Block Kit blocks; the App
// draws them with the shared block renderer inside the dialog chrome,
// and this model adds the scroll window and the size a click is routed
// against.
package appview

import (
	"github.com/rivo/uniseg"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/gammons/slk/internal/bubbles/chrome"
	"github.com/gammons/slk/internal/bubbles/entrylist"
	"github.com/gammons/slk/internal/bubbles/selection"
	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/messages/blockkit"
)

// frameRows is the vertical chrome around the body: the box's top and
// bottom border and padding (4), the title line and the blank line
// after it (2), and the blank line and footer (2).
const frameRows = 8

// Model is a modal's presentation state: the view and its scroll
// offset. It holds no rendering cache; the App reparses the view's
// blocks at every draw, as dialogs do.
type Model struct {
	view    *core.AppView
	yOffset int

	// actionAt maps a rendered button's (block_id, action_id) to its
	// index in view.Actions. Identity, not position, so a hit presses
	// the button it was drawn from even if the renderer and the action
	// list ever disagree on an ordinal.
	actionAt map[actionKey]int
	// hits are the visible buttons' footprints in box-local
	// coordinates, recorded by the last View.
	hits []actionHit
	// clicked is the action a hit-test last landed on, which the click
	// router then presses.
	clicked int

	// lastWidth and lastHeight are the box's outer size from the last
	// View, which BoxSize reports for the modal click router. lastBody
	// is the body window a page key moves.
	lastWidth  int
	lastHeight int
	lastBody   int
	lastTotal  int

	// Text selection over the body lines (select.go). plain mirrors the
	// rendered lines for column math; lastBodyTop and lastLeftPad map a
	// box-local click to a content line and column.
	sel         selection.Range
	hasSel      bool
	plain       []entrylist.PlainLine
	lastBodyTop int
	lastLeftPad int
	// inputValueRows holds each editable input's value rows (plain,
	// the bar trimmed) as the last render wrapped them, for mapping a
	// click or a vertical cursor move onto a place in the text;
	// inputEndRows is the row each field's value ends on, so a click
	// below it selects text instead of editing the field.
	inputValueRows [][]string
	inputEndRows   []int

	// editIdx is the input field being edited, an index into inputs;
	// -1 when none. editCur is the cursor column within the last line
	// of its text.
	editIdx int
	editCur int
	// inputs are the view's input fields (block index into
	// view.Blocks, ids, and the typed text, seeded from the field's
	// initial value).
	inputs []inputField
	// inputRows is the row each input's label starts on, aligned with
	// inputs, from the last View.
	inputRows []int
}

// inputField is one editable input of the view. teamID and appID
// bound the field to the dialog it belongs to: typed text survives a
// re-shown view of the same app only.
type inputField struct {
	block     int // index into view.Blocks
	blockID   string
	actionID  string
	teamID    string
	appID     string
	viewID    string
	kind      string
	multiline bool
	text      string
}

// actionKey identifies a rendered button the way a press echoes it.
type actionKey struct{ blockID, actionID string }

// actionHit is one visible button's footprint in box-local coordinates.
type actionHit struct {
	action           int
	rowStart, rowEnd int
	colStart, colEnd int
}

// New returns an empty model, which renders nothing.
func New() Model { return Model{} }

// SetView installs a modal, replacing any already shown (a pushed view
// included). A nil view clears it.
func (m *Model) SetView(v *core.AppView) {
	m.view = v
	m.actionAt = actionIndexMap(v)
	m.hits = nil
	m.yOffset = 0
	m.plain = nil
	m.clearSelection()
	m.seedInputs()
}

// InputCount is how many editable input fields the view has.
func (m *Model) InputCount() int { return len(m.inputs) }

// EditingInput is the input field being edited, or -1.
func (m *Model) EditingInput() int { return m.editIdx }

// BeginEdit starts editing input i.
func (m *Model) BeginEdit(i int) {
	if i < 0 || i >= len(m.inputs) {
		return
	}
	m.editIdx = i
	m.editCur = len([]rune(m.inputs[i].text))
}

// MultilineEdit reports whether the field being edited takes newlines.
func (m *Model) MultilineEdit() bool {
	return m.editIdx >= 0 && m.inputs[m.editIdx].multiline
}

// PasteEdit inserts text at the cursor of the field being edited.
func (m *Model) PasteEdit(text string) {
	if m.editIdx < 0 || text == "" {
		return
	}
	f := &m.inputs[m.editIdx]
	runes := []rune(f.text)
	f.text = string(runes[:m.editCur]) + text + string(runes[m.editCur:])
	m.editCur += len([]rune(text))
}

// NextInput moves editing to the following field, wrapping to none
// when the last one is edited (the caller then submits or scrolls).
func (m *Model) NextInput() {
	if m.editIdx < 0 {
		return
	}
	if m.editIdx+1 < len(m.inputs) {
		m.editIdx++
		m.editCur = len([]rune(m.inputs[m.editIdx].text))
		return
	}
	m.editIdx, m.editCur = -1, 0
}

// PrevInput moves editing to the previous field, or to the first one.
func (m *Model) PrevInput() {
	if len(m.inputs) == 0 {
		return
	}
	i := m.editIdx - 1
	if i < 0 {
		i = 0
	}
	m.editIdx = i
	m.editCur = len([]rune(m.inputs[i].text))
}

// StopEdit leaves the input field without changing its text.
func (m *Model) StopEdit() { m.editIdx, m.editCur = -1, 0 }

// CursorLeft moves the editing cursor one rune left, if it can.
func (m *Model) CursorLeft() {
	if m.editIdx >= 0 && m.editCur > 0 {
		m.editCur--
	}
}

// CursorRight moves the editing cursor one rune right, if it can.
func (m *Model) CursorRight() {
	if m.editIdx < 0 {
		return
	}
	if m.editCur < len([]rune(m.inputs[m.editIdx].text)) {
		m.editCur++
	}
}

// CursorHome moves the editing cursor to the start of the field.
func (m *Model) CursorHome() {
	if m.editIdx >= 0 {
		m.editCur = 0
	}
}

// CursorEnd moves the editing cursor to the end of the field.
func (m *Model) CursorEnd() {
	if m.editIdx >= 0 {
		m.editCur = len([]rune(m.inputs[m.editIdx].text))
	}
}

// CursorUp moves the editing cursor one value row up, keeping its
// column (a multiline field only; a single-line field has one row).
func (m *Model) CursorUp() {
	m.cursorVertical(-1)
}

// CursorDown moves the editing cursor one value row down.
func (m *Model) CursorDown() {
	m.cursorVertical(1)
}

func (m *Model) cursorVertical(dir int) {
	if m.editIdx < 0 {
		return
	}
	if m.editIdx >= len(m.inputValueRows) {
		return
	}
	rows := m.inputValueRows[m.editIdx]
	if len(rows) < 2 {
		return
	}
	row, k, ok := blockkit.InputCursorCell(m.inputs[m.editIdx].text, rows, m.editCur)
	col := 0
	rr := []rune(rows[row])
	if ok {
		for j := 0; j < k && j < len(rr); j++ {
			col += blockkit.CellWidth(string(rr[j]))
		}
	} else {
		// The cursor sits past a row's runes (the end of the text, or a
		// character the wrap dropped): its column is the row's end.
		col = uniseg.StringWidth(rows[row])
	}
	target := row + dir
	if target < 0 || target >= len(rows) {
		return
	}
	m.editCur = blockkit.InputCursorFromCell(m.inputs[m.editIdx].text, rows, target, col)
}

// DeleteAtCursor deletes the rune at the cursor (the "delete" key);
// a cursor at the end deletes nothing.
func (m *Model) DeleteAtCursor() {
	if m.editIdx < 0 {
		return
	}
	f := &m.inputs[m.editIdx]
	runes := []rune(f.text)
	if m.editCur >= len(runes) {
		return
	}
	f.text = string(runes[:m.editCur]) + string(runes[m.editCur+1:])
}

// editAtClick begins editing input i with the cursor at the cell a
// click landed on: col and row are box-local. The value cells start
// two columns into the field's content (the ▌ bar) on the row after
// the label, wrapping at the same width the renderer wraps at.
func (m *Model) editAtClick(i, col, row int) {
	m.BeginEdit(i)
	if m.editIdx != i {
		return
	}
	targetRow := row - (m.lastBodyTop + m.inputRows[i] + 1 - m.yOffset)
	if targetRow < 0 {
		targetRow = 0
	}
	targetCol := col - (m.lastLeftPad + 2)
	if targetCol < 0 {
		targetCol = 0
	}
	rows := m.inputValueRows[i]
	if i >= len(m.inputValueRows) {
		rows = nil
	}
	m.editCur = blockkit.InputCursorFromCell(m.inputs[i].text, rows, targetRow, targetCol)
}

// trimPlainBar drops a value row's two-cell head (the ▌ bar of the
// first row, the indent of a wrapped one) from a plain rendered line.
func trimPlainBar(plain string) string {
	runes := []rune(plain)
	if len(runes) >= 2 {
		return string(runes[2:])
	}
	return ""
}

// ClickInput begins editing the field at the box-local cell, with the
// cursor where the click landed; reports whether a field was hit.
func (m *Model) ClickInput(col, row int) bool {
	i, ok := m.HitInput(row)
	if !ok {
		return false
	}
	m.editAtClick(i, col, row)
	return true
}

// InputText is the text of input i.
func (m *Model) InputText(i int) string {
	if i < 0 || i >= len(m.inputs) {
		return ""
	}
	return m.inputs[i].text
}

// typeIntoEdit applies one keystroke to the field being edited: a rune
// appends at the cursor, backspace deletes before it. Returns whether
// anything changed.
func (m *Model) typeIntoEdit(key string) bool {
	if m.editIdx < 0 {
		return false
	}
	f := &m.inputs[m.editIdx]
	runes := []rune(f.text)
	switch key {
	case "backspace":
		if m.editCur <= 0 || len(runes) == 0 {
			return false
		}
		f.text = string(runes[:m.editCur-1]) + string(runes[m.editCur:])
		m.editCur--
	case "enter":
		if !f.multiline {
			return false // the caller submits the form instead
		}
		f.text = string(runes[:m.editCur]) + "\n" + string(runes[m.editCur:])
		m.editCur++
	default:
		r := []rune(key)
		if len(r) != 1 {
			return false
		}
		f.text = string(runes[:m.editCur]) + string(r) + string(runes[m.editCur:])
		m.editCur++
	}
	return true
}

// TypeIntoEdit applies one keystroke to the field being edited (see
// typeIntoEdit). Returns whether anything changed.
func (m *Model) TypeIntoEdit(key string) bool { return m.typeIntoEdit(key) }

// InputState is the submission state of every input field:
// values[block_id][action_id] = {type, value}.
func (m *Model) InputState() map[string]map[string]core.ViewSubmitValue {
	out := make(map[string]map[string]core.ViewSubmitValue, len(m.inputs))
	for _, f := range m.inputs {
		v, ok := out[f.blockID]
		if !ok {
			v = map[string]core.ViewSubmitValue{}
			out[f.blockID] = v
		}
		kind := f.kind
		if kind == "" {
			kind = "plain_text_input"
		}
		v[f.actionID] = core.ViewSubmitValue{Type: kind, Value: f.text}
	}
	return out
}

// applyEditedValues copies the typed texts into the parsed blocks so the
// next render shows them, and marks the field being edited with its
// cursor so the renderer draws it. Called by View before rendering.
func (m *Model) applyEditedValues() {
	if m.view == nil {
		return
	}
	for i, f := range m.inputs {
		if b, ok := m.view.Blocks[f.block].(blockkit.InputBlock); ok {
			b.Value = f.text
			b.Cursor = -1
			if i == m.editIdx {
				b.Cursor = m.editCur
			}
			m.view.Blocks[f.block] = b
		}
	}
}

// seedInputs collects the view's input fields, keeping their typed
// text when the same field is already being edited (a submit that
// answers with "errors" re-shows the view; the user's typing must
// survive), and clears the editing state otherwise.
func (m *Model) seedInputs() {
	var prev map[string]string
	if len(m.inputs) > 0 {
		// The old fields, before the slice is rebuilt, keyed by the
		// dialog they belong to so an unrelated app's form can never
		// inherit another app's typed text.
		prev = make(map[string]string, len(m.inputs))
		for _, f := range m.inputs {
			prev[f.teamID+"\x00"+f.appID+"\x00"+f.viewID+"\x00"+f.blockID+"\x00"+f.actionID] = f.text
		}
	}
	// A re-delivery of the same view (the app pushes view_opened
	// again, or a refetch of it lands) must not kick the user out of
	// the field being edited: restore the edit onto the same field,
	// cursor at its end, when it still exists.
	var editing string
	if m.editIdx >= 0 && m.editIdx < len(m.inputs) {
		f := m.inputs[m.editIdx]
		editing = f.teamID + "\x00" + f.appID + "\x00" + f.viewID + "\x00" + f.blockID + "\x00" + f.actionID
	}
	m.inputs = m.inputs[:0]
	m.editIdx, m.editCur = -1, 0
	if m.view == nil {
		return
	}
	for i, b := range m.view.Blocks {
		in, ok := b.(blockkit.InputBlock)
		if !ok || !in.IsTextInput() {
			continue
		}
		text := in.Value
		key := m.view.TeamID + "\x00" + m.view.AppID + "\x00" + m.view.ViewID + "\x00" + in.BlockID + "\x00" + in.ActionID
		if prev != nil {
			if t, seen := prev[key]; seen {
				text = t
			}
		}
		f := inputField{
			block: i, blockID: in.BlockID, actionID: in.ActionID,
			teamID: m.view.TeamID, appID: m.view.AppID, viewID: m.view.ViewID,
			multiline: in.Multiline, kind: in.ElementKind, text: text,
		}
		m.inputs = append(m.inputs, f)
		if editing != "" && key == editing {
			// The position among the editable fields, not the block
			// index: a non-editable input before this one would make
			// the block index point past the end of m.inputs.
			m.editIdx = len(m.inputs) - 1
			m.editCur = len([]rune(f.text))
		}
	}
}

// actionIndexMap maps each action's (block_id, action_id) to its index
// in v.Actions. A duplicate key keeps the first.
func actionIndexMap(v *core.AppView) map[actionKey]int {
	if v == nil || len(v.Actions) == 0 {
		return nil
	}
	out := make(map[actionKey]int, len(v.Actions))
	for i, act := range v.Actions {
		k := actionKey{blockID: act.BlockID, actionID: act.ActionID}
		if _, dup := out[k]; !dup {
			out[k] = i
		}
	}
	return out
}

// HitAction returns the index in Actions of the button drawn at (row,
// col) in the last View's box-local coordinates. ok is false when that
// cell is not on a button.
func (m *Model) HitAction(row, col int) (int, bool) {
	for _, h := range m.hits {
		if row >= h.rowStart && row < h.rowEnd && col >= h.colStart && col < h.colEnd {
			return h.action, true
		}
	}
	return 0, false
}

// ClickAt records the button under the box-local cell and reports
// whether there was one (the pointClickable contract). A cell that is
// not on a button may still be on a form field; the caller can ask
// HitInput before falling back to a text selection.
func (m *Model) ClickAt(_, _, localX, localY int) bool {
	action, ok := m.HitAction(localY, localX)
	if ok {
		m.clicked = action
	}
	return ok
}

// HitInput returns the index in inputs of the form field drawn at the
// box-local row, and whether the row is inside one. A field spans from
// its label row to the next field's label row (label, value and hint
// all start its edit), the last one to the end of the body.
func (m *Model) HitInput(localRow int) (int, bool) {
	if m.view == nil {
		return 0, false
	}
	end := len(m.plain)
	for i, start := range m.inputRows {
		stop := end
		if i+1 < len(m.inputRows) {
			stop = m.inputRows[i+1]
		}
		if i < len(m.inputEndRows) && m.inputEndRows[i] < stop {
			// The field ends at its value rows: a hint below it, or a
			// trailing section after the last field, stays selectable.
			stop = m.inputEndRows[i]
		}
		rowStart := m.lastBodyTop + start - m.yOffset
		rowEnd := m.lastBodyTop + stop - m.yOffset
		if localRow >= rowStart && localRow < rowEnd {
			return i, true
		}
	}
	return 0, false
}

// LastClickAction is the action the last successful ClickAt landed on.
func (m *Model) LastClickAction() int { return m.clicked }

// Clear forgets the modal.
func (m *Model) Clear() {
	if m.view == nil {
		return
	}
	m.view = nil
	m.actionAt = nil
	m.hits = nil
	m.yOffset = 0
	m.lastWidth, m.lastHeight = 0, 0
	m.plain = nil
	m.inputs = nil
	m.editIdx, m.editCur = -1, 0
	m.clearSelection()
}

// Current returns the installed view, nil when there is none.
func (m *Model) Current() *core.AppView { return m.view }

// ScrollUp moves the content up n lines.
func (m *Model) ScrollUp(n int) {
	if n <= 0 {
		return
	}
	m.setOffset(m.yOffset - n)
}

// ScrollDown moves the content down n lines, clamped in View.
func (m *Model) ScrollDown(n int) {
	if n <= 0 {
		return
	}
	m.setOffset(m.yOffset + n)
}

// GoToTop scrolls to the first line.
func (m *Model) GoToTop() { m.setOffset(0) }

// GoToBottom scrolls to the last page.
func (m *Model) GoToBottom() { m.setOffset(m.maxOffset()) }

// PageSize is the number of body rows the last View drew.
func (m *Model) PageSize() int {
	if m.lastBody < 1 {
		return 1
	}
	return m.lastBody
}

func (m *Model) maxOffset() int {
	max := m.lastTotal - m.PageSize()
	if max < 0 {
		return 0
	}
	return max
}

func (m *Model) setOffset(off int) {
	if max := m.maxOffset(); off > max {
		off = max
	}
	if off < 0 {
		off = 0
	}
	if off == m.yOffset {
		return
	}
	m.yOffset = off
}

// modalWidth is the box's outer width: two thirds of the terminal,
// clamped so a dialog stays readable on a wide screen and usable on a
// narrow one.
func modalWidth(termWidth int) int {
	w := termWidth * 2 / 3
	if w < 40 {
		w = 40
	}
	if w > 90 {
		w = 90
	}
	if w > termWidth {
		w = termWidth
	}
	if w < 1 {
		w = 1
	}
	return w
}

// View renders the modal as a box termWidth columns wide and at most
// termHeight rows tall. ctx is the Block Kit host context the App
// builds; the model does not own it because the render needs the
// pane's names and emoji settings.
func (m *Model) View(termWidth, termHeight int, ctx blockkit.Context) string {
	if m.view == nil {
		return ""
	}
	s := messages.ChromeStyles()
	boxW := modalWidth(termWidth)
	innerW := boxW - 4 // border and padding, both sides
	if innerW < 1 {
		innerW = 1
	}

	m.applyEditedValues()
	res := blockkit.Render(m.view.Blocks, ctx, innerW)
	lines := res.Lines
	m.lastTotal = len(lines)

	bodyH := termHeight - frameRows
	if bodyH < 1 {
		bodyH = 1
	}
	if bodyH > len(lines) {
		bodyH = len(lines)
	}
	if bodyH < 1 {
		bodyH = 1
	}
	m.lastBody = bodyH
	// inputRows stays index-aligned with inputs: both hold only the
	// plain_text_input fields. RenderResult.InputRows has one row per
	// input block of any element kind, so the non-editable ones are
	// skipped here -- otherwise a click hit by row would hand
	// BeginEdit an index that skips a field, or one past the end that
	// it silently drops.
	m.inputRows = m.inputRows[:0]
	m.inputValueRows = m.inputValueRows[:0]
	m.inputEndRows = m.inputEndRows[:0]
	ri := 0
	for _, b := range m.view.Blocks {
		in, ok := b.(blockkit.InputBlock)
		if !ok {
			continue
		}
		if in.IsTextInput() && ri < len(res.InputRows) {
			m.inputRows = append(m.inputRows, res.InputRows[ri])
		}
		ri++
	}
	m.plain = make([]entrylist.PlainLine, len(lines))
	for i, line := range lines {
		if p := entrylist.PlainLines(line); len(p) > 0 {
			m.plain[i] = p[0]
		}
	}
	// Each editable input's value rows, from the plain mirror of the
	// rendered lines (the bar trimmed), for mapping a click or a
	// vertical cursor move onto a place in the text.
	m.inputValueRows = m.inputValueRows[:0]
	m.inputEndRows = m.inputEndRows[:0]
	ri = 0
	for _, b := range m.view.Blocks {
		in, ok := b.(blockkit.InputBlock)
		if !ok {
			continue
		}
		if in.IsTextInput() && ri < len(res.InputRows) {
			start, end := res.InputRows[ri]+1, len(lines)
			if ri < len(res.InputValueEnds) {
				end = res.InputValueEnds[ri]
			}
			m.inputEndRows = append(m.inputEndRows, end)
			rows := make([]string, 0, max(0, end-start))
			for l := start; l < end && l < len(m.plain); l++ {
				rows = append(rows, trimPlainBar(m.plain[l].Text))
			}
			m.inputValueRows = append(m.inputValueRows, rows)
		}
		ri++
	}

	if max := len(lines) - bodyH; max < 0 {
		m.yOffset = 0
	} else if m.yOffset > max {
		m.yOffset = max
	}
	if m.yOffset < 0 {
		m.yOffset = 0
	}
	if m.editIdx >= 0 && m.editIdx < len(m.inputRows) {
		// Keep the field being edited in view: Tab into a field below
		// the window, or a multiline answer growing past it, must not
		// move the typing out of sight. The edit handler owns the
		// navigation keys, so the user cannot scroll it back.
		row := m.inputRows[m.editIdx]
		if row < m.yOffset {
			m.yOffset = row
		} else if row >= m.yOffset+bodyH {
			m.yOffset = row - bodyH + 1
		}
	}
	end := m.yOffset + bodyH
	if end > len(lines) {
		end = len(lines)
	}
	body := make([]string, 0, bodyH)
	for i := m.yOffset; i < end; i++ {
		body = append(body, lines[i])
	}
	if len(lines) == 0 {
		body = nil
	}

	// Record the visible buttons' footprints for the click router. The
	// body starts under the border, padding, title and blank line; its
	// columns start after the border and padding.
	bodyTop := chrome.BodyTop(s, false)
	leftPad := s.Box.GetBorderLeftSize() + s.Box.GetPaddingLeft()
	m.lastBodyTop, m.lastLeftPad = bodyTop, leftPad
	m.overlaySelection(body, m.yOffset)
	m.hits = m.hits[:0]
	for _, ah := range res.ActionHits {
		action, ok := m.actionAt[actionKey{blockID: ah.BlockID, actionID: ah.ActionID}]
		if !ok {
			continue
		}
		rowStart := bodyTop + ah.RowStart - m.yOffset
		if rowStart < bodyTop || rowStart >= bodyTop+bodyH {
			continue
		}
		m.hits = append(m.hits, actionHit{
			action:   action,
			rowStart: rowStart, rowEnd: rowStart + (ah.RowEnd - ah.RowStart),
			colStart: leftPad + ah.ColStart, colEnd: leftPad + ah.ColEnd,
		})
	}

	title := m.view.Title
	if title == "" {
		title = "App dialog"
	}
	box := chrome.Frame{
		Title:  title,
		Body:   body,
		Empty:  "This dialog has no content.",
		Footer: s.Footer.Render(m.footer(m.view)),
	}.Render(s, boxW)
	m.lastWidth = lipgloss.Width(box)
	m.lastHeight = lipgloss.Height(box)
	return box
}

// footer is the key hint under the dialog. The view's own button labels
// are not drawn: slk closes the dialog locally, and a submit slk cannot
// perform would only mislead.
func (m *Model) footer(v *core.AppView) string {
	parts := make([]string, 0, 3)
	if len(v.Actions) > 0 {
		parts = append(parts, "b buttons")
	}
	if len(m.inputs) > 0 {
		// i starts editing the first field; the field's own keys then
		// apply (enter submits a single-line field, esc stops editing).
		parts = append(parts, "i edit")
	}
	if v.SubmitLabel != "" {
		// Also for a submit-only view with no editable fields, so the
		// key that finishes it is advertised.
		parts = append(parts, "enter submit")
	}
	parts = append(parts, "esc close")
	return strings.Join(parts, " · ")
}

// BoxSize reports the box's outer size from the last View, for the
// modal click router. (0, 0) when nothing was drawn yet.
func (m *Model) BoxSize(int, int) (int, int) {
	if m.view == nil || m.lastWidth == 0 || m.lastHeight == 0 {
		return 0, 0
	}
	return m.lastWidth, m.lastHeight
}
