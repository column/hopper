package tmux

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/testkit/tmuxtest"
)

func TestMain(m *testing.M) {
	cleanupTmux, err := tmuxtest.Isolate()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	cleanupTmux()
	os.Exit(code)
}

func newTestTmux(t *testing.T) *Tmux {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux is not installed")
	}
	tm := New(fmt.Sprintf("hopper-test-%d-%d", os.Getpid(), time.Now().UnixNano()))
	t.Cleanup(func() { _ = tm.KillServer(context.Background()) })
	return tm
}

func waitForPane(
	t *testing.T,
	tm *Tmux,
	session, want string,
) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		pane, err := tm.CapturePane(context.Background(), session)
		if err == nil && strings.Contains(pane, want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("pane of %s never showed %q; last capture %q (%v)", session, want, pane, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestTargetsMatchOnlyTheExactSessionName(t *testing.T) {
	ctx := context.Background()
	tm := newTestTmux(t)
	for _, name := range []string{"s-1-review", "s-10"} {
		if err := tm.NewSession(ctx, Session{Name: name, Dir: t.TempDir(), Command: []string{"cat"}}); err != nil {
			t.Fatalf("new session %s: %v", name, err)
		}
	}

	if ok, err := tm.HasSession(ctx, "s-1"); err != nil || ok {
		t.Errorf("has-session s-1 = %v, %v; want false, nil (s-1-review and s-10 must not match)", ok, err)
	}
	if ok, err := tm.HasSession(ctx, "s-10"); err != nil || !ok {
		t.Errorf("has-session s-10 = %v, %v; want true, nil", ok, err)
	}
	if err := tm.LoadBuffer(ctx, "b-s-1", "for s-1"); err != nil {
		t.Fatalf("load buffer: %v", err)
	}
	if err := tm.PasteBuffer(ctx, "b-s-1", "s-1"); err == nil {
		t.Error("paste to missing session s-1 succeeded; it must not fall back to a prefix match")
	}
	if err := tm.SendKeys(ctx, "s-1", "Enter"); err == nil {
		t.Error("send-keys to missing session s-1 succeeded; it must not fall back to a prefix match")
	}
}

func TestPasteAndEnterDeliverAMultiLineMessage(t *testing.T) {
	ctx := context.Background()
	tm := newTestTmux(t)
	if err := tm.NewSession(ctx, Session{Name: "s-cat", Dir: t.TempDir(), Command: []string{"cat"}}); err != nil {
		t.Fatalf("new session: %v", err)
	}
	if err := tm.LoadBuffer(ctx, "b-cat", "first line\nsecond 'quoted' line"); err != nil {
		t.Fatalf("load buffer: %v", err)
	}
	if err := tm.PasteBuffer(ctx, "b-cat", "s-cat"); err != nil {
		t.Fatalf("paste: %v", err)
	}
	if err := tm.SendKeys(ctx, "s-cat", "Enter"); err != nil {
		t.Fatalf("send enter: %v", err)
	}
	waitForPane(t, tm, "s-cat", "second 'quoted' line")
	if out, err := tm.Run(ctx, nil, "list-buffers", "-F", "#{buffer_name}"); err != nil || strings.Contains(string(out), "b-cat") {
		t.Errorf("buffer b-cat still exists after paste: %q %v", out, err)
	}
}

func TestNewSessionSetsEnvironmentAndDirectory(t *testing.T) {
	ctx := context.Background()
	tm := newTestTmux(t)
	dir := t.TempDir()
	err := tm.NewSession(ctx, Session{
		Name:    "s-env",
		Dir:     dir,
		Env:     map[string]string{"HOPPER_SESSION": "s-env", "WITH_SPACE": "a b"},
		Command: []string{"sh", "-c", `echo "id=$HOPPER_SESSION sp=$WITH_SPACE pwd=$(pwd -P)"; sleep 5`},
	})
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	realDir, err := evalDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	waitForPane(t, tm, "s-env", "id=s-env sp=a b pwd="+realDir)
	if out, err := tm.Run(ctx, nil, "show-options", "-Av", "-t", "=s-env:", "status"); err != nil || strings.TrimSpace(string(out)) != "off" {
		t.Errorf("status = %q, %v; want off", out, err)
	}
}

func TestEnsureSessionMakesTheSessionOnceAndSetsItsOptions(t *testing.T) {
	ctx := context.Background()
	tm := newTestTmux(t)
	dir := t.TempDir()
	for range 2 {
		if err := tm.EnsureSession(ctx, Session{Name: "t-1-shell", Dir: dir}); err != nil {
			t.Fatalf("ensure session: %v", err)
		}
	}
	if out, err := tm.Run(ctx, nil, "list-sessions", "-F", "#{session_name}"); err != nil || string(out) != "t-1-shell\n" {
		t.Fatalf("sessions = %q, %v; want just t-1-shell", out, err)
	}
	if err := tm.SetSessionOption(ctx, "t-1-shell", "mouse", "on"); err != nil {
		t.Fatalf("set option: %v", err)
	}
	if out, err := tm.Run(ctx, nil, "show-options", "-v", "-t", "=t-1-shell:", "mouse"); err != nil || strings.TrimSpace(string(out)) != "on" {
		t.Errorf("mouse = %q, %v; want on", out, err)
	}
}

func TestKillSessionEndsIt(t *testing.T) {
	ctx := context.Background()
	tm := newTestTmux(t)
	if err := tm.NewSession(ctx, Session{Name: "s-kill", Dir: t.TempDir(), Command: []string{"cat"}}); err != nil {
		t.Fatalf("new session: %v", err)
	}
	if err := tm.KillSession(ctx, "s-kill"); err != nil {
		t.Fatalf("kill: %v", err)
	}
	if ok, err := tm.HasSession(ctx, "s-kill"); err != nil || ok {
		t.Errorf("has-session after kill = %v, %v; want false, nil", ok, err)
	}
}

func TestHasSessionWithNoServerIsFalse(t *testing.T) {
	tm := newTestTmux(t)
	if ok, err := tm.HasSession(context.Background(), "anything"); err != nil || ok {
		t.Errorf("has-session with no server = %v, %v; want false, nil", ok, err)
	}
}

func TestServerEnvDropsTheLaunchingSessionsIdentity(t *testing.T) {
	got := serverEnv([]string{
		"PATH=/bin", "CLAUDECODE=1", "CLAUDE_CODE_SESSION_ID=x", "CLAUDE_CODE_OAUTH_TOKEN=t", "CLAUDE_CONFIG_DIR=/c",
		"TMUX=/tmp/s,1,0", "HOPPER_SESSION=s-1", "HOPPER_HOME=/h", "ANTHROPIC_MODEL=m",
	})
	want := []string{"PATH=/bin", "CLAUDE_CONFIG_DIR=/c", "HOPPER_HOME=/h", "ANTHROPIC_MODEL=m"}
	if !slices.Equal(got, want) {
		t.Errorf("serverEnv = %v, want %v", got, want)
	}
}

func evalDir(dir string) (string, error) {
	out, err := exec.Command("sh", "-c", "cd \"$1\" && pwd -P", "sh", dir).Output()
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", dir, err)
	}
	return strings.TrimSpace(string(out)), nil
}

func TestSocketPathFollowsTMUXTMPDIR(t *testing.T) {
	t.Setenv("TMUX_TMPDIR", "/scratch/t")
	if got, want := New("hopper").SocketPath(), fmt.Sprintf("/scratch/t/tmux-%d/hopper", os.Getuid()); got != want {
		t.Errorf("SocketPath() = %q, want %q", got, want)
	}
	t.Setenv("TMUX_TMPDIR", "")
	if got, want := New("hopper").SocketPath(), fmt.Sprintf("/tmp/tmux-%d/hopper", os.Getuid()); got != want {
		t.Errorf("SocketPath() = %q, want %q", got, want)
	}
}

func TestAMissingTMUXTMPDIRIsCreatedSoTheSocketIsWhereSocketPathSays(t *testing.T) {
	base, err := os.MkdirTemp("/tmp", "hx")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	t.Setenv("TMUX_TMPDIR", filepath.Join(base, "t"))
	if err := EnsureTmpDir(); err != nil {
		t.Fatal(err)
	}
	tm := newTestTmux(t)
	if err := tm.NewSession(context.Background(), Session{Name: "s-cat", Dir: t.TempDir(), Command: []string{"cat"}}); err != nil {
		t.Fatalf("new session: %v", err)
	}
	if _, err := os.Stat(tm.SocketPath()); err != nil {
		t.Errorf("no socket at %s: %v", tm.SocketPath(), err)
	}
}
