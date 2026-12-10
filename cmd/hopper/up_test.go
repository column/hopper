package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/column/hopper/internal/client"
)

func TestListenPageKeepsItsPortAndKey(t *testing.T) {
	home := t.TempDir()
	port := func(ln net.Listener) int { return ln.Addr().(*net.TCPAddr).Port }

	ln, first, err := listenPage(home, "")
	if err != nil {
		t.Fatalf("first listen: %v", err)
	}
	if first.Port != port(ln) || len(first.Key) < 32 {
		t.Errorf("first page = %+v on port %d", first, port(ln))
	}
	ln.Close()

	ln, again, err := listenPage(home, "")
	if err != nil {
		t.Fatalf("listen again: %v", err)
	}
	if again != first || port(ln) != first.Port {
		t.Errorf("after a restart the page is %+v on port %d, want %+v", again, port(ln), first)
	}

	// The old listener still holds the port, as another program would.
	moved, fallback, err := listenPage(home, "")
	if err != nil {
		t.Fatalf("listen with the port taken: %v", err)
	}
	defer moved.Close()
	ln.Close()
	if fallback.Port == first.Port || fallback.Port != port(moved) || fallback.Key != first.Key {
		t.Errorf("with the port taken the page is %+v, want another port and the same key", fallback)
	}
	if saved, err := client.LoadPage(home); err != nil || saved != fallback {
		t.Errorf("saved page = %+v, %v; want %+v", saved, err, fallback)
	}

	if _, _, err := listenPage(home, "0.0.0.0:0"); err == nil {
		t.Error("listening off loopback was allowed")
	}
}

func TestThePrintedPairCommandTakesATokenThatStartsWithADash(t *testing.T) {
	t.Cleanup(func() { _ = upCmd.Flags().Set("pair", "false") })
	if err := upCmd.ParseFlags([]string{"--pair", "http://127.0.0.1:7467", "--", "-t3HKSMRo"}); err != nil {
		t.Fatalf("parse: %v", err)
	}
	args := upCmd.Flags().Args()
	if err := upCmd.Args(upCmd, args); err != nil {
		t.Fatalf("args %q: %v", args, err)
	}
	if args[1] != "-t3HKSMRo" {
		t.Errorf("token is %q; want -t3HKSMRo", args[1])
	}
}

// A second hopper up, while one runs, opens the running one's window only
// when asked to; with --no-window it prints the page link and opens nothing.
func TestASecondUpOpensAWindowOnlyWithoutNoWindow(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	cfg, err := client.NewConfig("http://127.0.0.1:7467", "token")
	if err != nil {
		t.Fatal(err)
	}
	if err := client.SaveConfig(home, cfg); err != nil {
		t.Fatal(err)
	}
	running, err := client.OpenCursors(ctx, filepath.Join(home, cursorsFile))
	if err != nil {
		t.Fatal(err)
	}
	defer running.Close()
	const page = "http://127.0.0.1:58771/?key=k"
	state, _ := json.Marshal(upState{PID: 4242, URL: page})
	if err := os.WriteFile(filepath.Join(home, upStateFile), state, 0o600); err != nil {
		t.Fatal(err)
	}
	var opened []string
	old, oldApp := openAppWindow, installedApp
	openAppWindow = func(_ context.Context, u string) error {
		opened = append(opened, u)
		return nil
	}
	installedApp = func(context.Context, string) string { return "" }
	t.Cleanup(func() { openAppWindow, installedApp = old, oldApp })

	out := captureStdout(t, func() {
		if err := runUp(ctx, home, "", false); err != nil {
			t.Errorf("second up with --no-window: %v", err)
		}
	})
	if len(opened) != 0 {
		t.Errorf("--no-window opened %q", opened)
	}
	if !strings.Contains(out, "pid 4242") || !strings.Contains(out, page) {
		t.Errorf("--no-window printed %q; want the pid and the page link", out)
	}

	captureStdout(t, func() {
		if err := runUp(ctx, home, "", true); err != nil {
			t.Errorf("second up: %v", err)
		}
	})
	if len(opened) != 1 || opened[0] != page {
		t.Errorf("without --no-window opened %q; want %q", opened, page)
	}
}

func TestUpSaysWhetherTheHopperAppIsInstalled(t *testing.T) {
	const page = "http://127.0.0.1:58771/?key=secret"
	const shim = "/Users/b/Applications/Chrome Apps.localized/hopper.app"
	if got := appNote("darwin", shim, page); got != "The hopper app is installed: "+shim {
		t.Errorf("installed: %q", got)
	}
	got := appNote("darwin", "", page)
	if !strings.Contains(got, "open http://127.0.0.1:58771/ in a Chrome tab") || !strings.Contains(got, "Install hopper") {
		t.Errorf("not installed: %q; want how to install it from the page's origin", got)
	}
	if strings.Contains(got, "secret") {
		t.Errorf("not installed: %q prints the launch key", got)
	}
	if got := appNote("linux", "", page); got != "" {
		t.Errorf("off macOS: %q, want nothing", got)
	}
}

func captureStdout(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = old }()
	f()
	w.Close()
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}
