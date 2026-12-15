package ui

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/bubbles/ansi"
	"github.com/gammons/slk/internal/bubbles/chrome"
	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ui/messages"
	"github.com/gammons/slk/internal/ui/styles"
)

const (
	scheduleLocalLayout  = "2006-01-02 15:04"
	scheduleLocalHint    = "YYYY-MM-DD HH:MM"
	scheduleTargetLines  = 2
	scheduleCustomRow    = 3
	scheduleInputTooLong = "Date and time is too long; use " + scheduleLocalHint
)

type scheduleChoice struct {
	at      time.Time
	problem string
}

type schedulePicker struct {
	target      draftScheduleTarget
	destination string
	location    *time.Location
	presets     [scheduleCustomRow]scheduleChoice
	labels      [scheduleCustomRow + 1]string
	selected    int
	custom      bool
	input       string
	preview     time.Time
	problem     string
}

func (a *App) openSchedulePicker(target draftScheduleTarget) {
	now := a.now()
	daysToMonday := (int(time.Monday)-int(now.Weekday())+6)%7 + 1
	// Do calendar arithmetic on the wall date, not elapsed 24-hour days.
	// Resolve each future wall time in the actual local zone at that date.
	wallNine := time.Date(now.Year(), now.Month(), now.Day(), 9, 0, 0, 0, time.UTC)
	layout := messages.TimestampLayout()
	preset := func(days int) (scheduleChoice, string) {
		wall := wallNine.AddDate(0, 0, days)
		choice := resolveScheduleWallTime(wall, now.Location())
		if !choice.at.IsZero() {
			wall = choice.at
		}
		return choice, wall.Format(layout)
	}
	tomorrow, tomorrowClock := preset(1)
	monday, mondayClock := preset(daysToMonday)
	a.schedulePicker = schedulePicker{
		target:      target,
		destination: a.draftLabel(core.DraftKey{ChannelID: target.key.ChannelID}),
		location:    now.Location(),
		presets: [scheduleCustomRow]scheduleChoice{
			tomorrow,
			{at: now.Add(30 * time.Minute).Truncate(time.Second)},
			monday,
		},
		labels: [scheduleCustomRow + 1]string{"Tomorrow at " + tomorrowClock, "In 30 minutes", "Next Monday at " + mondayClock, "Custom date and time…"},
	}
	a.SetMode(ModeSchedule)
}

// resolveScheduleWallTime interprets the UTC clock fields as local fields.
// time.Date can silently normalize a gap or pick either side of a fold.
// Compare the wall time to detect a gap, then try the offsets immediately
// before and after the chosen zone period to detect a second occurrence.
func resolveScheduleWallTime(wall time.Time, loc *time.Location) scheduleChoice {
	at := time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), 0, 0, loc)
	_, offset := at.Zone()
	if at.Unix()+int64(offset) != wall.Unix() {
		return scheduleChoice{problem: "This local time does not exist (clock change)"}
	}
	start, end := at.ZoneBounds()
	for _, bound := range [...]time.Time{start, end} {
		if bound.IsZero() {
			continue
		}
		neighbor := bound
		if bound.Equal(start) {
			neighbor = bound.Add(-time.Nanosecond)
		}
		_, otherOffset := neighbor.Zone()
		if offset != otherOffset {
			_, candidateOffset := time.Unix(wall.Unix()-int64(otherOffset), 0).In(loc).Zone()
			if candidateOffset == otherOffset {
				return scheduleChoice{problem: "Ambiguous local time; use :schedule <RFC3339 time> with an offset"}
			}
		}
	}
	return scheduleChoice{at: at}
}

func handleScheduleMode(a *App, msg tea.KeyMsg) tea.Cmd {
	p := &a.schedulePicker
	k := normalizeFinderKey(msg)
	if k == "esc" {
		if p.custom {
			p.custom, p.input, p.preview, p.problem = false, "", time.Time{}, ""
		} else {
			a.SetMode(ModeNormal)
		}
		return nil
	}
	if p.custom {
		return a.handleScheduleCustomKey(msg, k)
	}
	switch k {
	case "down", "j":
		p.selectRow(min(p.selected+1, len(p.labels)-1))
	case "up", "k":
		p.selectRow(max(p.selected-1, 0))
	case "enter":
		if p.selected == scheduleCustomRow {
			p.custom, p.problem = true, ""
			return nil
		}
		choice := p.presets[p.selected]
		if choice.problem != "" {
			return nil // already shown below the selected preset
		}
		return a.confirmScheduleChoice(choice.at)
	}
	return nil
}

func (a *App) handleScheduleCustomKey(msg tea.KeyMsg, key string) tea.Cmd {
	p := &a.schedulePicker
	switch key {
	case "enter":
		if p.problem == scheduleInputTooLong {
			return nil
		}
		if !p.preview.IsZero() {
			return a.confirmScheduleChoice(p.preview)
		}
		wall, err := time.Parse(scheduleLocalLayout, p.input)
		if err != nil || wall.Format(scheduleLocalLayout) != p.input {
			p.problem = "Enter a local date and time as " + scheduleLocalHint
			return nil
		}
		choice := resolveScheduleWallTime(wall, p.location)
		p.problem = choice.problem
		if choice.problem != "" {
			return nil
		}
		if choice.at.Unix() <= a.now().Unix() {
			p.problem = scheduleFuture
			return nil
		}
		p.preview = choice.at
	case "backspace":
		if p.input != "" {
			_, n := utf8.DecodeLastRuneInString(p.input)
			p.setInput(p.input[:len(p.input)-n])
		}
	case "ctrl+u":
		p.setInput("")
	default:
		p.insert(msg.Key().Text)
	}
	return nil
}

func (p *schedulePicker) setInput(s string) {
	p.input, p.preview, p.problem = s, time.Time{}, ""
}

func (p *schedulePicker) insert(text string) {
	if text == "" {
		return
	}
	// Refuse the whole edit rather than truncating an invalid paste into a
	// valid wall time. Typing, Backspace or Ctrl+U can correct the input.
	if len(text) > len(scheduleLocalLayout)-len(p.input) {
		p.preview, p.problem = time.Time{}, scheduleInputTooLong
		return
	}
	p.setInput(p.input + strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return ' '
	}, text))
}

func (a *App) confirmScheduleChoice(at time.Time) tea.Cmd {
	p := &a.schedulePicker
	cmd, problem := a.queueSchedule(at, &p.target)
	if problem != "" {
		p.problem = problem
		return nil
	}
	a.SetMode(ModeNormal)
	return cmd
}

func (p *schedulePicker) selectRow(i int) {
	if p.selected != i {
		p.selected, p.problem = i, ""
	}
}

// The body reserves two destination lines and one exact-time line around
// the shared list. Keep the preview on screen even when the list scrolls.
func (p *schedulePicker) presetList(s chrome.Styles, termHeight int) chrome.List {
	total := len(p.labels)
	start, end := chrome.Window(p.selected, total, max(termHeight-scheduleBoxHeight(s), 1))
	return chrome.List{Start: start, End: end, Total: total}
}

func scheduleBoxHeight(s chrome.Styles) int {
	// Frame plus the title, two separators, preview and footer.
	return s.Box.GetVerticalFrameSize() + scheduleTargetLines + 5
}

func (p *schedulePicker) BoxSize(termWidth, termHeight int) (int, int) {
	s := messages.ChromeStyles()
	rows := 1 // custom input line
	if !p.custom {
		list := p.presetList(s, termHeight)
		rows = list.End - list.Start
	}
	return min(termWidth, 76), scheduleBoxHeight(s) + rows
}

func (p *schedulePicker) ClickRow(_, termHeight, localY int) bool {
	s := messages.ChromeStyles()
	list := p.presetList(s, termHeight)
	row := localY - chrome.BodyTop(s, false) - scheduleTargetLines
	if row < 0 || row >= list.End-list.Start {
		return false
	}
	p.selectRow(list.Start + row)
	return true
}

// Both schedule displays supply their own zone, so a configured clock
// that includes MST must not repeat it or crowd out the numeric offset.
func scheduleClockLayout() string {
	return strings.TrimSpace(strings.ReplaceAll(messages.TimestampLayoutWithSeconds(), "MST", ""))
}

func scheduleDateLine(at time.Time, width int) string {
	clock := scheduleClockLayout()
	full := "When: " + at.Format("Mon, Jan 2 2006 "+clock+" MST (UTC-07:00)")
	if ansi.Truncate(full, width) == full {
		return full
	}
	// Drop the weekday and zone abbreviation before cutting either the
	// date or numeric offset.
	return at.Format("2006-01-02 " + clock + " UTC-07:00")
}

func (p *schedulePicker) view(termWidth, termHeight int) string {
	s := messages.ChromeStyles()
	width := min(termWidth, 76)
	inner := max(width-s.Box.GetHorizontalFrameSize(), 1)
	line := func(text string) string { return s.Row.Render(ansi.Truncate(text, inner)) }
	scope := "Channel message"
	if ts := p.target.key.ThreadTS; ts != "" {
		scope = "Thread only"
		if p.target.broadcast {
			scope = "Also posts to channel"
		}
		scope += " · Thread " + ts
	}
	frame := chrome.Frame{Title: "Schedule message", Body: []string{line("To: " + p.destination), line(scope)}}
	hint := "↑/↓ or j/k Select · Enter Choose · Esc Close"
	when := "Enter a local date and time"
	if p.custom {
		frame.Input = chrome.FilterInput(s, ansi.TruncateLeft(p.input, max(inner-3, 1)), scheduleLocalHint)
		hint = "Enter Preview · Esc Back"
		if !p.preview.IsZero() {
			when = scheduleDateLine(p.preview, inner)
			hint = "Enter Schedule · Esc Back"
		}
	} else {
		list := p.presetList(s, termHeight)
		rows := make([]string, 0, list.End-list.Start)
		rowWidth := list.ContentWidth(inner)
		for i := list.Start; i < list.End; i++ {
			style := s.Row
			if i == p.selected {
				style = s.RowSelected
			}
			label := ansi.Truncate(p.labels[i], rowWidth)
			rows = append(rows, style.Width(rowWidth).Render(label))
		}
		frame.Body = append(frame.Body, list.Rows(s, p.selected, rows)...)
		if p.selected != scheduleCustomRow {
			choice := p.presets[p.selected]
			when = choice.problem
			if when == "" {
				when = scheduleDateLine(choice.at, inner)
				hint = "↑/↓ or j/k Select · Enter Schedule · Esc Close"
				if ansi.Truncate(hint, inner) != hint {
					hint = "Enter Schedule · Esc Close"
				}
			}
		}
	}
	frame.Body = append(frame.Body, line(when))
	frame.Footer = s.Footer.Render(ansi.Truncate(hint, inner))
	if p.problem != "" {
		frame.Footer = s.Row.Foreground(styles.Error).Render(ansi.Truncate(p.problem, inner))
	}
	return frame.Render(s, width)
}
