package brief

import (
	"errors"
	"strings"
	"testing"

	"github.com/column/hopper/internal/validate"
)

func TestFieldLimits(t *testing.T) {
	full := Fields{Goal: strings.Repeat("g", 400), Status: strings.Repeat("s", 400)}
	tests := []struct {
		name   string
		modify func(*Fields)
		want   string
	}{
		{"everything at its limit", func(*Fields) {}, ""},
		{"no status", func(f *Fields) { f.Status = "" }, ""},
		{"a goal of a sentence or two", func(f *Fields) {
			f.Goal = "Todos become hopper's own records. The brief is the goal and the list."
		}, ""},
		{"limits count characters, not bytes", func(f *Fields) { f.Status = strings.Repeat("é", 400) }, ""},
		{"missing goal", func(f *Fields) { f.Goal = "" }, "goal is required"},
		{"long goal", func(f *Fields) { f.Goal += "g" }, "goal is 401 characters; the limit is 400. Cut 1: one to three sentences"},
		{"long status", func(f *Fields) { f.Status += strings.Repeat("s", 60) }, "status is 460 characters; the limit is 400. Cut 60: keep only what the todos don't say"},
		{"the old todo list", func(f *Fields) { f.Todo = []string{"a step"} }, "--todo and --done are gone"},
		{"the old done list", func(f *Fields) { f.Done = []string{"a step"} }, "hopper todo add"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := full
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
