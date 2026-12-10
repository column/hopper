package doctor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/harness"
	"github.com/column/hopper/internal/tailscale"
)

type box struct {
	outputs   map[string]string
	failing   map[string]bool
	status    api.DaemonStatus
	statusErr error
	self      tailscale.Self
	free      uint64
	setupErr  error
	appErr    error
	env       string
}

func healthyBox() *box {
	return &box{
		outputs: map[string]string{
			"tmux -V":                      "tmux 3.6a\n",
			"git --version":                "git version 2.50.1\n",
			"gh auth status":               "github.com\n  ✓ Logged in to github.com account ben (/home/ben/.config/gh/hosts.yml)\n",
			"claude --version":             "2.1.341 (Claude Code)\n",
			"claude auth status":           `{"loggedIn": true, "authMethod": "claude.ai", "email": "ben@example.com"}`,
			"codex --version":              "codex-cli 0.172.0\n",
			"crit --version":               "crit 0.24.0\n",
			"codex login status":           "Logged in using ChatGPT\n",
			"systemctl is-active nftables": "active\n",
			"systemctl --user show hopper --property=UnitFileState,ActiveState,MainPID":        "MainPID=4242\nActiveState=active\nUnitFileState=enabled\n",
			"loginctl show-user ben --property=Linger --value":                                 "yes\n",
			"findmnt --noheadings --output TARGET,SOURCE --target /home/ben/.hopper/hopper.db": "/home/ben /dev/nvme1n1\n",
		},
		failing: map[string]bool{},
		status:  api.DaemonStatus{Version: "v1", PID: 4242, DB: "/home/ben/.hopper/hopper.db", Listen: "100.64.0.5:7467"},
		self:    tailscale.Self{BackendState: "Running", DNSName: "devbox-ben.tail.ts.net", Tags: []string{"tag:ben-devbox"}},
		free:    179 << 30,
		env:     "LINEAR_API_KEY=lin_api_x\n",
	}
}

func (b *box) doctor(t *testing.T) *Doctor {
	t.Helper()
	envFile := filepath.Join(t.TempDir(), "env")
	if err := os.WriteFile(envFile, []byte(b.env), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}
	d := New(Config{User: "ben", Tag: "tag:ben-devbox", Version: "v1", EnvFile: envFile}, func(context.Context) (api.DaemonStatus, error) {
		return b.status, b.statusErr
	})
	d.command = func(_ context.Context, name string, args ...string) ([]byte, error) {
		key := strings.Join(append([]string{name}, args...), " ")
		out, ok := b.outputs[key]
		if !ok || b.failing[key] {
			return []byte(out), errors.New(key + ": exit status 1")
		}
		return []byte(out), nil
	}
	d.tailnetSelf = func(context.Context) (tailscale.Self, error) { return b.self, nil }
	d.diskSpace = func(string) (uint64, uint64, error) { return b.free, 196 << 30, nil }
	d.claudeSetup = func() error { return b.setupErr }
	d.githubApp = func(context.Context) (string, error) { return "app 7, installation 9 on column", b.appErr }
	return d
}

func failures(results []Result) []string {
	var names []string
	for _, r := range results {
		if r.Err != nil {
			names = append(names, r.Name)
		}
	}
	return names
}

func TestHealthyBoxPasses(t *testing.T) {
	results := healthyBox().doctor(t).Run(context.Background())
	if got := failures(results); len(got) > 0 {
		for _, r := range results {
			t.Logf("%s: %s %v", r.Name, r.Detail, r.Err)
		}
		t.Fatalf("failed: %v", got)
	}
	want := map[string]string{
		"gh auth":         "github.com account ben (/home/ben/.config/gh/hosts.yml)",
		"claude login":    "2.1.341 (Claude Code), claude.ai login as ben@example.com",
		"database volume": "/home/ben/.hopper/hopper.db on /dev/nvme1n1 mounted at /home/ben",
		"disk space":      "179.0 GiB free of 196.0 GiB on /home/ben/.hopper",
	}
	for _, r := range results {
		if w, ok := want[r.Name]; ok && r.Detail != w {
			t.Errorf("%s detail = %q, want %q", r.Name, r.Detail, w)
		}
	}
}

func TestAMissingCritOnlyWarns(t *testing.T) {
	b := healthyBox()
	delete(b.outputs, "crit --version")
	results := b.doctor(t).Run(context.Background())
	if got := failures(results); len(got) > 0 {
		t.Fatalf("failed: %v", got)
	}
	for _, r := range results {
		if r.Name == "crit" && !strings.Contains(r.Warning, "crit is not installed") {
			t.Errorf("crit: %+v, want a warning", r)
		}
	}
}

func TestGitHubAppCheck(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("github: {poll: 30s}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	detail, err := checkGitHubApp(context.Background(), path)
	if err != nil || !strings.HasPrefix(detail, "not configured") {
		t.Errorf("without an App: %q, %v", detail, err)
	}
	key := filepath.Join(dir, "app.pem")
	if err := os.WriteFile(key, []byte("not a key"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("github: {app_id: 7, app_key: "+key+", app_org: column}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := checkGitHubApp(context.Background(), path); err == nil || !strings.Contains(err.Error(), "must be 0600 (chmod 600 "+key+")") {
		t.Errorf("a key others can read: %v", err)
	}
	if err := os.Remove(key); err != nil {
		t.Fatal(err)
	}
	if _, err := checkGitHubApp(context.Background(), path); err == nil || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing key: %v", err)
	}
}

func TestEachProblemFailsItsCheck(t *testing.T) {
	tests := []struct {
		name     string
		breakBox func(*box)
		want     []string
	}{
		{
			name:     "gh logged out",
			breakBox: func(b *box) { b.failing["gh auth status"] = true },
			want:     []string{"gh auth"},
		},
		{
			name: "github app cannot mint",
			breakBox: func(b *box) {
				b.appErr = errors.New("github POST /app/installations/9/access_tokens: Bad credentials (HTTP 401)")
			},
			want: []string{"github app"},
		},
		{
			name:     "claude logged out",
			breakBox: func(b *box) { b.outputs["claude auth status"] = `{"loggedIn": false}` },
			want:     []string{"claude login"},
		},
		{
			name:     "claude would stop at a dialog",
			breakBox: func(b *box) { b.setupErr = harness.ErrClaudeNotSetUp },
			want:     []string{"claude setup"},
		},
		{
			name:     "codex missing",
			breakBox: func(b *box) { delete(b.outputs, "codex --version") },
			want:     []string{"codex login"},
		},
		{
			name:     "box without its tag",
			breakBox: func(b *box) { b.self.Tags = nil },
			want:     []string{"tailscale"},
		},
		{
			name:     "tailscale stopped",
			breakBox: func(b *box) { b.self.BackendState = "Stopped" },
			want:     []string{"tailscale"},
		},
		{
			name: "firewall not loaded",
			breakBox: func(b *box) {
				b.outputs["systemctl is-active nftables"] = "failed\n"
				b.failing["systemctl is-active nftables"] = true
			},
			want: []string{"tailnet firewall"},
		},
		{
			name:     "daemon on an older build",
			breakBox: func(b *box) { b.status.Version = "v0" },
			want:     []string{"daemon"},
		},
		{
			name:     "daemon without the HTTP API",
			breakBox: func(b *box) { b.status.Listen = "" },
			want:     []string{"daemon"},
		},
		{
			name:     "a daemon outside the unit holds the socket",
			breakBox: func(b *box) { b.status.PID = 999 },
			want:     []string{"systemd unit"},
		},
		{
			name: "unit not enabled",
			breakBox: func(b *box) {
				b.outputs["systemctl --user show hopper --property=UnitFileState,ActiveState,MainPID"] = "MainPID=4242\nActiveState=active\nUnitFileState=disabled\n"
			},
			want: []string{"systemd unit"},
		},
		{
			name:     "lingering off",
			breakBox: func(b *box) { b.outputs["loginctl show-user ben --property=Linger --value"] = "no\n" },
			want:     []string{"lingering"},
		},
		{
			name:     "oauth token in the env file",
			breakBox: func(b *box) { b.env = "LINEAR_API_KEY=lin_api_x\nexport CLAUDE_CODE_OAUTH_TOKEN=sk-ant-x\n" },
			want:     []string{"agent env"},
		},
		{
			name: "database on the root disk",
			breakBox: func(b *box) {
				b.outputs["findmnt --noheadings --output TARGET,SOURCE --target /home/ben/.hopper/hopper.db"] = "/ /dev/nvme0n1p1\n"
			},
			want: []string{"database volume"},
		},
		{
			name:     "disk nearly full",
			breakBox: func(b *box) { b.free = 2 << 30 },
			want:     []string{"disk space"},
		},
		{
			name:     "no daemon",
			breakBox: func(b *box) { b.statusErr = errors.New("hopper daemon is not running") },
			want:     []string{"daemon", "database volume", "disk space"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := healthyBox()
			tt.breakBox(b)
			got := failures(b.doctor(t).Run(context.Background()))
			if strings.Join(got, ",") != strings.Join(tt.want, ",") {
				t.Errorf("failed %v, want %v", got, tt.want)
			}
		})
	}
}
