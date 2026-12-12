package main

import (
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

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

func TestEventListParamsPassesTheTask(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    map[string]any
		wantErr bool
	}{
		{"newest", nil, map[string]any{"limit": 200, "newest": true}, false},
		{"task newest", []string{"--task", "t-abc", "--limit", "5"}, map[string]any{"limit": 5, "newest": true, "task": "t-abc"}, false},
		{"task after", []string{"--task", "t-abc", "--after", "0"}, map[string]any{"limit": 200, "after": int64(0), "task": "t-abc"}, false},
		{"empty task", []string{"--task", "", "--after", "0"}, nil, true},
		{"blank task", []string{"--task", "  "}, nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := &cobra.Command{}
			addEventsFlags(cmd)
			if err := cmd.ParseFlags(tt.args); err != nil {
				t.Fatalf("parse flags: %v", err)
			}
			got, err := eventListParams(cmd)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, want error %t", err, tt.wantErr)
			}
			if !maps.Equal(got, tt.want) {
				t.Errorf("params = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestEventDetailShowsATimersDueTimeOrItsEvent(t *testing.T) {
	tests := map[string]struct {
		payload string
		want    string
	}{
		"dated":   {`{"id":"timr_1","kind":"wait","due_at":"2026-12-12T09:11:00Z","reason":"test"}`, "timer=timr_1 kind=wait due=2026-12-12T09:11:00Z test"},
		"undated": {`{"id":"timr_2","kind":"wait","after_event":"deploy","after_offset":600000000000,"reason":"check"}`, "timer=timr_2 kind=wait due=after_deploy+10m0s check"},
	}
	for name, tt := range tests {
		if got := eventDetail(store.Event{Type: store.EventTimerCreated, Payload: []byte(tt.payload)}); got != tt.want {
			t.Errorf("%s: %q, want %q", name, got, tt.want)
		}
	}
}
