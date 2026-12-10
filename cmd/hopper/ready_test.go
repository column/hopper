package main

import (
	"slices"
	"testing"

	"github.com/column/hopper/internal/request"
)

func TestParseOptions(t *testing.T) {
	got, err := parseOptions([]string{"Land it => land", "Split=>split"})
	want := []request.Option{{Label: "Land it", Action: request.DoLand}, {Label: "Split", Action: "split"}}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("parseOptions = %+v, %v; want %+v", got, err, want)
	}
	for _, bad := range []string{"Land it", "=>land", "Land=>"} {
		if _, err := parseOptions([]string{bad}); err == nil {
			t.Errorf("parseOptions(%q) took it", bad)
		}
	}
}
