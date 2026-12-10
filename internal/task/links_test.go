package task

import (
	"slices"
	"testing"
)

func TestFoldLinks(t *testing.T) {
	set := func(url, label string) LinkChange { return LinkChange{Set: true, URL: url, Label: label} }
	rm := func(url string) LinkChange { return LinkChange{URL: url} }
	got := FoldLinks([]LinkChange{
		set("https://a.example/x", "A"),
		set("https://b.example/", ""),
		set("https://a.example/x", "A, renamed"),
		set("http://localhost:3000/app", ""),
		rm("https://b.example/"),
		rm("https://never.example/"),
		set("https://b.example/", "B again"),
	})
	want := []Link{
		{URL: "https://a.example/x", Text: "A, renamed", Source: "agent"},
		{URL: "http://localhost:3000/app", Text: "box:3000/app", Source: "agent", BoxPort: 3000},
		{URL: "https://b.example/", Text: "B again", Source: "agent"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("links = %+v\nwant %+v", got, want)
	}
}

func TestLinkText(t *testing.T) {
	tests := map[string]string{
		"https://claude.ai/public/artifacts/abc?x=1": "claude.ai/public/artifacts/abc",
		"https://example.com/":                       "example.com",
		"http://127.0.0.1:8080":                      "box:8080",
		"https://localhost/docs/":                    "box:443/docs",
		"http://localhost":                           "box:80",
		"http://[::1]:5173/":                         "box:5173",
		"http://app.localhost:5173/x":                "box:5173/x",
		"http://0.0.0.0:9000/":                       "box:9000",
	}
	for url, want := range tests {
		if got := LinkText(url, ""); got != want {
			t.Errorf("LinkText(%q) = %q, want %q", url, got, want)
		}
	}
	if got := LinkText("https://example.com/", "Dashboard"); got != "Dashboard" {
		t.Errorf("a label is shown as given: %q", got)
	}
}

func TestBoxPort(t *testing.T) {
	tests := map[string]int{
		"http://localhost:3000/app":   3000,
		"http://127.0.0.1:8080":       8080,
		"https://localhost/":          443,
		"http://localhost":            80,
		"http://[::1]:5173/":          5173,
		"http://app.localhost:5173/x": 5173,
		"http://0.0.0.0:9000/":        9000,
		"https://example.com:3000/":   0,
		"http://100.64.0.1:3000/":     0,
		"ftp://localhost:21/":         0,
		"http://localhost:99999/":     0,
		"not a url":                   0,
	}
	for url, want := range tests {
		if got := BoxPort(url); got != want {
			t.Errorf("BoxPort(%q) = %d, want %d", url, got, want)
		}
	}
}
