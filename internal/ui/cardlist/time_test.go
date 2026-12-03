package cardlist

import (
	"strings"
	"testing"
	"time"
)

func TestRelTimeAt_DaysNotCalendar(t *testing.T) {
	now := time.Date(2026, 11, 27, 15, 0, 0, 0, time.UTC)
	cases := []struct {
		ago  time.Duration
		want string
	}{
		{30 * time.Second, "now"},
		{8 * time.Minute, "8m ago"},
		{3 * time.Hour, "3h ago"},
		{8 * 24 * time.Hour, "8d ago"},
		{40 * 24 * time.Hour, "40d ago"},
	}
	for _, c := range cases {
		got := RelTimeAt(now, now.Add(-c.ago))
		if got != c.want {
			t.Errorf("age %s = %q, want %q", c.ago, got, c.want)
		}
		if strings.Contains(got, "Nov") || strings.Contains(got, "Jan") {
			t.Errorf("age %s used a calendar date: %q", c.ago, got)
		}
	}
}

func TestRelTimeTS_Empty(t *testing.T) {
	if got := RelTimeTS(""); got != "" {
		t.Fatalf("empty = %q", got)
	}
	if got := RelTimeTS("nope"); got != "" {
		t.Fatalf("garbage = %q", got)
	}
}
