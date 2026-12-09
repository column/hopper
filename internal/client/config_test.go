package client

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestConfigRoundTripsAndOnlyTheOwnerCanReadIt(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	if _, err := LoadConfig(home); !errors.Is(err, ErrNotPaired) {
		t.Fatalf("load before pairing: %v, want ErrNotPaired", err)
	}
	cfg, err := NewConfig(" http://127.0.0.1:7467/ ", " tok ")
	if err != nil {
		t.Fatalf("new config: %v", err)
	}
	if err := SaveConfig(home, cfg); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := LoadConfig(home)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if want := (Config{URL: "http://127.0.0.1:7467", Token: "tok"}); got != want {
		t.Errorf("loaded %+v, want %+v", got, want)
	}
	info, err := os.Stat(filepath.Join(home, configFile))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("mode %o, want 600", mode)
	}
}

func TestNewConfigRefusesABadURLOrToken(t *testing.T) {
	for _, tt := range []struct{ url, token string }{
		{"127.0.0.1:7467", "tok"},
		{"ftp://host", "tok"},
		{"http://host/v1", "tok"},
		{"http://host", "  "},
	} {
		if _, err := NewConfig(tt.url, tt.token); err == nil {
			t.Errorf("NewConfig(%q, %q) succeeded", tt.url, tt.token)
		}
	}
}
