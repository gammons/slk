package cardlist

import (
	"strconv"
	"strings"
	"time"
)

// RelTimeAt is the age of t as of now: "now", "3m ago", "3h ago", or
// "8d ago". It never switches to a calendar date.
func RelTimeAt(now, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + "m ago"
	case d < 24*time.Hour:
		return strconv.Itoa(int(d/time.Hour)) + "h ago"
	default:
		return strconv.Itoa(int(d/(24*time.Hour))) + "d ago"
	}
}

// RelTimeTS parses a Slack "seconds.micros" timestamp and formats it
// with RelTimeAt against time.Now. Empty or unparseable input is "".
func RelTimeTS(ts string) string {
	if ts == "" {
		return ""
	}
	secStr := ts
	if dot := strings.IndexByte(ts, '.'); dot >= 0 {
		secStr = ts[:dot]
	}
	sec, err := strconv.ParseInt(secStr, 10, 64)
	if err != nil {
		return ""
	}
	return RelTimeAt(time.Now(), time.Unix(sec, 0))
}
