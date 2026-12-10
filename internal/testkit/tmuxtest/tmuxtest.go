// Package tmuxtest keeps a test run's tmux servers in a directory of their
// own, so their sockets do not pile up in the user's /tmp/tmux-<uid>.
package tmuxtest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// Isolate points TMUX_TMPDIR at a new directory under /tmp, short enough
// for tmux's socket paths, for the rest of the run. The returned cleanup
// kills every tmux server left in it and removes it. Call it from TestMain.
func Isolate() (func(), error) {
	dir, err := os.MkdirTemp("/tmp", "hx")
	if err != nil {
		return nil, fmt.Errorf("make a tmux directory: %w", err)
	}
	if err := os.Setenv("TMUX_TMPDIR", dir); err != nil {
		return nil, fmt.Errorf("set TMUX_TMPDIR: %w", err)
	}
	return func() {
		sockets, _ := filepath.Glob(filepath.Join(dir, "tmux-*", "*"))
		for _, socket := range sockets {
			_ = exec.Command("tmux", "-S", socket, "kill-server").Run()
		}
		_ = os.RemoveAll(dir)
	}, nil
}
