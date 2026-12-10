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
		Goal: strings.Repeat("g", 500), Status: strings.Repeat("s", 400),
		Todo: items(3, 100), Done: items(3, 100),
	}
	tests := []struct {
		name   string
		modify func(*Fields)
		want   string
	}{
		{"everything at its limit", func(*Fields) {}, ""},
		{"no lists", func(f *Fields) { f.Todo, f.Done = nil, nil }, ""},
		{"bulleted lines", func(f *Fields) {
			f.Goal = "- Brief goal and status read by someone new to the ticket\n- So Ben can pick a task up cold"
			f.Status = "- Limits raised and the page renders markdown\n- Next: the skills"
		}, ""},
		{"limits count characters, not bytes", func(f *Fields) { f.Status = strings.Repeat("é", 400) }, ""},
		{"missing goal", func(f *Fields) { f.Goal = "" }, "goal is required"},
		{"missing status", func(f *Fields) { f.Status = " " }, "status is required"},
		{"long goal", func(f *Fields) { f.Goal += "g" }, "goal is 501 characters; the limit is 500. Cut 1: keep the few points"},
		{"long status", func(f *Fields) { f.Status += strings.Repeat("s", 60) }, "status is 460 characters; the limit is 400. Cut 60: say where things stand"},
		{"four done items", func(f *Fields) { f.Done = items(4, 1) }, "4 done items; the limit is 3. Drop 1: keep what a fresh session must not redo"},
		{"long done item", func(f *Fields) { f.Done[2] += "xx" }, "done item 3 is 102 characters; the limit is 100. Cut 2: one plain clause"},
		{"blank done item", func(f *Fields) { f.Done[0] = "" }, "done item 1 is required"},
		{"five todo items", func(f *Fields) { f.Todo = items(5, 1) }, "5 todo items; the limit is 3. Drop 2: keep the most immediate"},
		{"long todo item", func(f *Fields) { f.Todo[1] += "x" }, "todo item 2 is 101 characters; the limit is 100. Cut 1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := full
			f.Todo, f.Done = append([]string(nil), full.Todo...), append([]string(nil), full.Done...)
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
