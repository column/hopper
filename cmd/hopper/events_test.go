package main

import (
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/store"
)

func TestPrintEventsShowsTheDateOnlyAcrossDays(t *testing.T) {
	noon := time.Date(2026, 12, 9, 12, 0, 0, 0, time.Local)
	tests := []struct {
		name     string
		second   time.Time
		wantDate bool
	}{
		{"same day", noon.Add(time.Hour), false},
		{"next day", noon.Add(24 * time.Hour), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out strings.Builder
			events := []store.Event{{Seq: 1, Type: "test.a", At: noon}, {Seq: 2, Type: "test.b", At: tt.second}}
			if err := printEvents(&out, events); err != nil {
				t.Fatalf("print events: %v", err)
			}
			if got := strings.Contains(out.String(), "2026-12-09 12:00:00"); got != tt.wantDate {
				t.Errorf("date shown = %t, want %t:\n%s", got, tt.wantDate, out.String())
			}
		})
	}
}
