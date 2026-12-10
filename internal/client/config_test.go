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

func TestConfigKeepsThePCIAllowlistAndDefaultsItOff(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, configFile), []byte(`{"url":"http://h:1","token":"t"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadConfig(home); err != nil || got.PCIAllowlist {
		t.Fatalf("no field: %+v, %v; want off", got, err)
	}
	if err := SaveConfig(home, Config{URL: "http://h:1", Token: "t", PCIAllowlist: true}); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadConfig(home); err != nil || !got.PCIAllowlist {
		t.Fatalf("set: %+v, %v; want on", got, err)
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
