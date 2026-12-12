package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/web"
)

type updateHarness struct {
	*updater
	daemonBuild api.Build
	isBusy      bool
	fetched     int
	builds      string // the commit the fetched binary says it is
	fetchErr    error
	shown       *web.Update
	restarted   bool
	clock       time.Time
}

func newUpdateHarness(t *testing.T) *updateHarness {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "hopper")
	if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	h := &updateHarness{clock: time.Unix(1_800_000_000, 0)}
	h.updater = &updater{
		own: api.Build{Version: "1", Commit: "aaaa"},
		exe: exe,
		daemon: func(context.Context) (api.Build, error) {
			return h.daemonBuild, nil
		},
		quiesce: func() bool { return !h.isBusy },
		fetch: func(_ context.Context, commit, dir string) (string, error) {
			h.fetched++
			if h.fetchErr != nil {
				return "", h.fetchErr
			}
			bin := filepath.Join(dir, "hopper")
			return bin, os.WriteFile(bin, []byte("#!/bin/sh\necho "+h.builds+"\n"), 0o600)
		},
		commit:  builtCommit,
		show:    func(u *web.Update) { h.shown = u },
		restart: func() { h.restarted = true },
		now:     func() time.Time { return h.clock },
	}
	return h
}

func (h *updateHarness) exeContent(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(h.exe)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestHopperUpOnTheDaemonsBuildDoesNothing(t *testing.T) {
	h := newUpdateHarness(t)
	h.daemonBuild = api.Build{Version: "1", Commit: "aaaa"}
	h.shown = &web.Update{}
	if h.tick(context.Background()) || h.fetched != 0 || h.shown != nil {
		t.Errorf("restart = %v, fetched %d, shown %+v; want nothing to do", h.restarted, h.fetched, h.shown)
	}
}

func TestHopperUpUpdatesItselfToTheDaemonsBuild(t *testing.T) {
	h := newUpdateHarness(t)
	h.daemonBuild = api.Build{Version: "2", Commit: "bbbb"}
	h.builds = "bbbb"
	if !h.tick(context.Background()) || !h.restarted {
		t.Fatalf("tick did not restart; shown %+v", h.shown)
	}
	if got := h.exeContent(t); got != "#!/bin/sh\necho bbbb\n" {
		t.Errorf("binary = %q, want the fetched build", got)
	}
	entries, _ := os.ReadDir(filepath.Dir(h.exe))
	if len(entries) != 1 {
		t.Errorf("left %d files beside the binary, want only it", len(entries))
	}
}

func TestHopperUpWaitsForARunBeforeRestarting(t *testing.T) {
	h := newUpdateHarness(t)
	h.daemonBuild = api.Build{Version: "2", Commit: "bbbb"}
	h.builds = "bbbb"
	h.isBusy = true
	if h.tick(context.Background()) || h.restarted {
		t.Fatal("restarted during a run")
	}
	if h.shown == nil || h.shown.Commit != "bbbb" || !h.shown.Waiting || h.shown.Error != "" {
		t.Errorf("shown %+v, want the pending build waiting, with no error", h.shown)
	}
	h.isBusy = false
	if !h.tick(context.Background()) || h.fetched != 1 {
		t.Errorf("restarted = %v after the run, fetched %d times; want a restart with no second fetch", h.restarted, h.fetched)
	}
}

func TestHopperUpKeepsItsBinaryWhenTheUpdateFails(t *testing.T) {
	for name, set := range map[string]func(*updateHarness){
		"fetch":        func(h *updateHarness) { h.fetchErr = errors.New("CI on bbbb is still running") },
		"wrong commit": func(h *updateHarness) { h.builds = "cccc" },
	} {
		t.Run(name, func(t *testing.T) {
			h := newUpdateHarness(t)
			h.daemonBuild = api.Build{Version: "2", Commit: "bbbb"}
			set(h)
			if h.tick(context.Background()) || h.restarted {
				t.Fatal("restarted after a failed update")
			}
			if got := h.exeContent(t); got != "old" {
				t.Errorf("binary = %q, want it untouched", got)
			}
			if h.shown == nil || h.shown.Error == "" {
				t.Fatalf("shown %+v, want the failure for the page's banner", h.shown)
			}
			h.tick(context.Background())
			if h.fetched != 1 {
				t.Errorf("fetched %d times before the retry time, want 1", h.fetched)
			}
			h.clock = h.clock.Add(updateRetry)
			h.tick(context.Background())
			if h.fetched != 2 {
				t.Errorf("fetched %d times after the retry time, want 2", h.fetched)
			}
		})
	}
}

func TestADevBuildNeverUpdates(t *testing.T) {
	h := newUpdateHarness(t)
	h.own.Commit = ""
	h.daemonBuild = api.Build{Version: "2", Commit: "bbbb"}
	if h.tick(context.Background()) || h.fetched != 0 || h.shown != nil {
		t.Error("a dev build updated itself")
	}
}
