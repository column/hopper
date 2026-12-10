package client

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPageRoundTripsPrivately(t *testing.T) {
	home := t.TempDir()
	if p, err := LoadPage(home); err != nil || p != (Page{}) {
		t.Fatalf("load with no file = %+v, %v; want a zero page", p, err)
	}
	want := Page{Port: 57888, Key: "k"}
	if err := SavePage(home, want); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := LoadPage(home)
	if err != nil || got != want {
		t.Errorf("load = %+v, %v; want %+v", got, err, want)
	}
	info, err := os.Stat(filepath.Join(home, pageFile))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("page file mode = %v, %v; want 0600", info.Mode().Perm(), err)
	}
}
