// Package when reads the times hopper's commands and plan files take: a
// duration from now, a clock time today, a day or a local time.
package when

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var relative = regexp.MustCompile(`^(\d+)([mhdw])$`)

// Parse reads a time: a duration from now (90m, 4h, 3d, 2w), a
// clock time today (18:10), a day (2026-12-18, at 09:00 local time), a local
// time (2026-12-18 14:30) or RFC 3339.
func Parse(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, fmt.Errorf("a time is required: 90m, 3d, 18:10, 2026-12-18, \"2026-12-18 14:30\" or RFC 3339")
	}
	if m := relative.FindStringSubmatch(s); m != nil {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			return time.Time{}, fmt.Errorf("read %q: %w", s, err)
		}
		unit := map[string]time.Duration{"m": time.Minute, "h": time.Hour, "d": 24 * time.Hour, "w": 7 * 24 * time.Hour}[m[2]]
		return now.Add(time.Duration(n) * unit), nil
	}
	if t, err := time.ParseInLocation("15:04", s, time.Local); err == nil {
		y, m, d := now.In(time.Local).Date()
		return time.Date(y, m, d, t.Hour(), t.Minute(), 0, 0, time.Local), nil
	}
	if t, err := time.ParseInLocation(time.DateOnly, s, time.Local); err == nil {
		return t.Add(9 * time.Hour), nil
	}
	if t, err := time.ParseInLocation("2006-01-02 15:04", s, time.Local); err == nil {
		return t, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("%q is not a time: give 90m, 3d, 18:10, 2026-12-18, \"2026-12-18 14:30\" or RFC 3339", s)
}
