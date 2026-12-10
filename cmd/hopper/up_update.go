package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/web"
)

const (
	updateInterval = 2 * time.Minute
	updateRetry    = 15 * time.Minute
	// updateArtifact is the CI artifact that holds main's laptop build.
	updateArtifact = "hopper-darwin-arm64"
	updateRepo     = "column/hopper"
)

// errRestart ends hopper up so that it execs its updated binary.
var errRestart = errors.New("hopper up updated itself; restarting")

// updater keeps hopper up on the daemon's build. A box-side deploy moves the
// daemon on without the laptop; the updater then fetches the same commit's
// laptop build from CI, swaps it in and restarts hopper up, waiting while a
// run is in flight. When it can't, the page says so and Ben restarts it.
type updater struct {
	own    api.Build
	exe    string
	daemon func(context.Context) (api.Build, error)
	// quiesce stops runs from starting if none is running, and says whether
	// it did; hopper up then restarts at once.
	quiesce func() bool
	fetch   func(ctx context.Context, commit, dir string) (string, error)
	commit  func(ctx context.Context, binary string) (string, error)
	show    func(*web.Update)
	restart func()
	now     func() time.Time

	failed    string
	failedErr string
	retryAt   time.Time
	// installed is the commit swapped in, waiting for runs to end.
	installed string
}

func (u *updater) Run(ctx context.Context) error {
	for {
		if u.tick(ctx) {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(updateInterval):
		}
	}
}

// tick checks the daemon's build once and reports whether hopper up is
// restarting into it.
func (u *updater) tick(ctx context.Context) bool {
	b, err := u.daemon(ctx)
	if err != nil {
		slog.Debug("read the daemon's build", "err", err)
		return false
	}
	if u.own.Commit == "" || b.Commit == "" || b.Commit == u.own.Commit {
		u.show(nil)
		return false
	}
	pending := web.Update{Version: b.Version, Commit: b.Commit}
	if b.Commit == u.failed && u.now().Before(u.retryAt) {
		pending.Error = u.failedErr
		u.show(&pending)
		return false
	}
	if u.installed != b.Commit {
		if err := u.install(ctx, b.Commit); err != nil {
			slog.Warn("hopper up could not update itself to the daemon's build", "commit", b.Commit, "err", err)
			u.failed, u.failedErr, u.retryAt = b.Commit, err.Error(), u.now().Add(updateRetry)
			pending.Error = u.failedErr
			u.show(&pending)
			return false
		}
		u.installed = b.Commit
	}
	if !u.quiesce() {
		pending.Error = "a run is in flight; hopper up restarts into the update once it ends"
		u.show(&pending)
		return false
	}
	slog.Info("hopper up updated itself to the daemon's build", "version", b.Version, "commit", b.Commit)
	u.restart()
	return true
}

// install puts commit's build in place of this binary: it is fetched beside
// it, checked to be that commit, and renamed over it.
func (u *updater) install(ctx context.Context, commit string) error {
	dir, err := os.MkdirTemp(filepath.Dir(u.exe), ".hopper-update-")
	if err != nil {
		return fmt.Errorf("make a directory for the new build: %w", err)
	}
	defer os.RemoveAll(dir)
	binary, err := u.fetch(ctx, commit, dir)
	if err != nil {
		return err
	}
	if err := os.Chmod(binary, 0o755); err != nil {
		return err
	}
	got, err := u.commit(ctx, binary)
	if err != nil {
		return fmt.Errorf("run the new build: %w", err)
	}
	if got != commit {
		return fmt.Errorf("the build fetched for %s says it is %q", short(commit), got)
	}
	if err := os.Rename(binary, u.exe); err != nil {
		return fmt.Errorf("replace %s: %w", u.exe, err)
	}
	return nil
}

// fetchFromCI downloads commit's laptop build from its CI run on main.
func fetchFromCI(ctx context.Context, commit, dir string) (string, error) {
	if runtime.GOOS+"/"+runtime.GOARCH != "darwin/arm64" {
		return "", fmt.Errorf("CI builds hopper up for darwin/arm64 only, not %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	out, err := runGH(ctx, "run", "list", "-R", updateRepo, "--commit", commit, "--workflow", "CI", "--event", "push",
		"--json", "databaseId,status,conclusion", "--jq", `.[0] // empty | "\(.databaseId) \(.status) \(.conclusion)"`)
	if err != nil {
		return "", err
	}
	run := strings.Fields(out)
	switch {
	case len(run) == 0:
		return "", fmt.Errorf("no CI run on main for %s", short(commit))
	case len(run) < 3 || run[1] != "completed":
		return "", fmt.Errorf("CI on %s is still running", short(commit))
	case run[2] != "success":
		return "", fmt.Errorf("CI on %s concluded %s", short(commit), run[2])
	}
	if _, err := runGH(ctx, "run", "download", run[0], "-R", updateRepo, "-n", updateArtifact, "-D", dir); err != nil {
		return "", err
	}
	return filepath.Join(dir, "hopper"), nil
}

func runGH(ctx context.Context, args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("gh %s: %w: %s", args[0]+" "+args[1], err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

// builtCommit asks a hopper binary which commit it was built from.
func builtCommit(ctx context.Context, binary string) (string, error) {
	out, err := exec.CommandContext(ctx, binary, "version", "--commit").Output()
	return strings.TrimSpace(string(out)), err
}

// reexec replaces this process with the updated binary, without opening
// another window: the page already open reconnects to it.
func reexec(exe string) error {
	args := slices.Clone(os.Args)
	if !slices.Contains(args, "--no-window") {
		args = append(args, "--no-window")
	}
	return syscall.Exec(exe, args, os.Environ())
}

func short(commit string) string {
	if len(commit) > 7 {
		return commit[:7]
	}
	return commit
}
