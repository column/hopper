package brief

import (
	"errors"
	"strings"
	"testing"

	"github.com/column/hopper/internal/validate"
)

func TestFieldLimits(t *testing.T) {
	items := func(n, length int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = strings.Repeat("x", length)
		}
		return out
	}
	full := Fields{
		Goal: strings.Repeat("g", 200), Status: strings.Repeat("s", 600),
		Done: items(7, 120), Next: items(3, 120), Decided: items(7, 160),
	}
	tests := []struct {
		name   string
		modify func(*Fields)
		want   string
	}{
		{"everything at its limit", func(*Fields) {}, ""},
		{"no lists", func(f *Fields) { f.Done, f.Next, f.Decided = nil, nil, nil }, ""},
		{"missing goal", func(f *Fields) { f.Goal = "" }, "goal is required"},
		{"missing status", func(f *Fields) { f.Status = "" }, "status is required"},
		{"long goal", func(f *Fields) { f.Goal += "g" }, "goal is 201 characters; the limit is 200"},
		{"long status", func(f *Fields) { f.Status += "s" }, "status is 601 characters; the limit is 600"},
		{"eight done items", func(f *Fields) { f.Done = items(8, 1) }, "8 done items; the limit is 7"},
		{"long done item", func(f *Fields) { f.Done[6] += "x" }, "done item 7 is 121 characters; the limit is 120"},
		{"four next steps", func(f *Fields) { f.Next = items(4, 1) }, "4 next steps; the limit is 3"},
		{"long decision", func(f *Fields) { f.Decided[0] += "x" }, "decision 1 is 161 characters; the limit is 160"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := full
			f.Done, f.Next, f.Decided = append([]string(nil), full.Done...), append([]string(nil), full.Next...), append([]string(nil), full.Decided...)
			tt.modify(&f)
			err := f.Validate()
			if tt.want == "" {
				if err != nil {
					t.Errorf("got %v, want no error", err)
				}
				return
			}
			if !errors.Is(err, validate.ErrInvalid) || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got %v, want an invalid-input error containing %q", err, tt.want)
			}
		})
	}
}
