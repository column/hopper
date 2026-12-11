package main

import (
	"testing"
	"time"
)

func TestParseWhen(t *testing.T) {
	now := time.Date(2026, 12, 11, 15, 0, 0, 0, time.Local)
	for in, want := range map[string]time.Time{
		"90m":                  now.Add(90 * time.Minute),
		"4h":                   now.Add(4 * time.Hour),
		"3d":                   now.Add(72 * time.Hour),
		"2w":                   now.Add(14 * 24 * time.Hour),
		"18:10":                time.Date(2026, 12, 11, 18, 10, 0, 0, time.Local),
		"2026-12-18":           time.Date(2026, 12, 18, 9, 0, 0, 0, time.Local),
		"2026-12-18 14:30":     time.Date(2026, 12, 18, 14, 30, 0, 0, time.Local),
		"2026-12-18T14:30:00Z": time.Date(2026, 12, 18, 14, 30, 0, 0, time.UTC),
	} {
		got, err := parseWhen(in, now)
		if err != nil || !got.Equal(want) {
			t.Errorf("parseWhen(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "soon", "3y", "-2d", "12/18", "25:00"} {
		if _, err := parseWhen(in, now); err == nil {
			t.Errorf("parseWhen(%q) read a time", in)
		}
	}
}
