package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/gh"
)

func TestHTTPListenAddr(t *testing.T) {
	tests := []struct {
		name          string
		listen, owner string
		dev           bool
		want          string
		wantErr       bool
	}{
		{name: "no HTTP without --listen or --dev", want: ""},
		{name: "--listen with an owner", listen: "100.64.0.5:7467", owner: "ben@example.com", want: "100.64.0.5:7467"},
		{name: "--listen without an owner", listen: "100.64.0.5:7467", wantErr: true},
		{name: "--dev defaults to localhost", dev: true, want: devListenAddr},
		{name: "--dev on a loopback port", dev: true, listen: "127.0.0.1:9000", want: "127.0.0.1:9000"},
		{name: "--dev on localhost", dev: true, listen: "localhost:9000", want: "localhost:9000"},
		{name: "--dev refuses a tailnet address", dev: true, listen: "100.64.0.5:7467", wantErr: true},
		{name: "--dev refuses all interfaces", dev: true, listen: ":7467", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := httpListenAddr(tt.listen, tt.dev, tt.owner)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("got %q, want an error", got)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("got %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

func TestResolveTailnetHost(t *testing.T) {
	ipv4 := func(context.Context) (string, error) { return "100.101.162.48", nil }
	down := func(context.Context) (string, error) { return "", errors.New("tailscale is stopped") }
	tests := []struct {
		name    string
		addr    string
		lookup  func(context.Context) (string, error)
		want    string
		wantErr bool
	}{
		{name: "tailnet host", addr: "tailnet:7467", lookup: ipv4, want: "100.101.162.48:7467"},
		{name: "an address is kept", addr: "100.64.0.5:7467", lookup: down, want: "100.64.0.5:7467"},
		{name: "no HTTP", addr: "", lookup: down, want: ""},
		{name: "tailscale down", addr: "tailnet:7467", lookup: down, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolveTailnetHost(context.Background(), tt.addr, tt.lookup)
			if (err != nil) != tt.wantErr || got != tt.want {
				t.Errorf("got %q, %v; want %q, error %v", got, err, tt.want, tt.wantErr)
			}
		})
	}
}

func TestHarnessCommandsFallBackToTheConfig(t *testing.T) {
	cfg, err := config.Parse([]byte("harness:\n  codex: {command: [/opt/codex, --profile, box]}\n"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := harnessCommands([]string{"claude=/tmp/fakeagent --script /tmp/s.json"}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got["claude"], []string{"/tmp/fakeagent", "--script", "/tmp/s.json"}) || !slices.Equal(got["codex"], []string{"/opt/codex", "--profile", "box"}) {
		t.Errorf("got %q, want claude from the flag and codex from the config", got)
	}
	got, err = harnessCommands([]string{"codex=/tmp/fakeagent"}, cfg)
	if err != nil || !slices.Equal(got["codex"], []string{"/tmp/fakeagent"}) || !slices.Equal(got["claude"], []string{"claude"}) {
		t.Errorf("got %q, %v; want the flag over the config and claude's default", got, err)
	}
}

func TestParseHarnessCommands(t *testing.T) {
	got, err := parseHarnessCommands([]string{"claude=/tmp/fakeagent --script /tmp/s.json"})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if want := []string{"/tmp/fakeagent", "--script", "/tmp/s.json"}; !slices.Equal(got["claude"], want) || len(got) != 1 {
		t.Errorf("got %q, want claude=%q", got, want)
	}
	if got, err := parseHarnessCommands(nil); err != nil || len(got) != 0 {
		t.Errorf("no flags: got %q, %v", got, err)
	}
	for _, bad := range [][]string{
		{"claude"},
		{"claude="},
		{"claude=  "},
		{"gemini=/bin/gemini"},
		{"claude=/a", "claude=/b"},
	} {
		if _, err := parseHarnessCommands(bad); err == nil {
			t.Errorf("%q: got nil error", bad)
		}
	}
}

func TestAKeyOthersCanReadStopsTheDaemonWithTheFix(t *testing.T) {
	key := filepath.Join(t.TempDir(), "github-app.pem")
	if err := os.WriteFile(key, []byte("-----BEGIN RSA PRIVATE KEY-----\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := githubReader(config.GitHubApp{ID: 7, Key: key, Org: "column"})
	if err == nil || !strings.Contains(err.Error(), "github.app_key: ") || !strings.Contains(err.Error(), "(chmod 600 "+key+")") {
		t.Errorf("start with a 0644 key: %v", err)
	}
	if r, err := githubReader(config.GitHubApp{}); err != nil || r != (gh.CLI{}) {
		t.Errorf("without an App: %#v, %v; want the gh login", r, err)
	}
}
