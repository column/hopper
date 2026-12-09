package web

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

const (
	openTimeout = 10 * time.Second
	macChrome   = "/Applications/Google Chrome.app"
)

// OpenWindow opens the page as a Chrome app window, without tabs or an address
// bar, so the page's keys are not taken by the browser. Without Chrome it opens
// the default browser.
func OpenWindow(ctx context.Context, pageURL string) error {
	ctx, cancel := context.WithTimeout(ctx, openTimeout)
	defer cancel()
	switch runtime.GOOS {
	case "darwin":
		if _, err := os.Stat(macChrome); err == nil {
			return run(ctx, "open", "-na", macChrome, "--args", "--app="+pageURL)
		}
		return run(ctx, "open", pageURL)
	default:
		return run(ctx, "xdg-open", pageURL)
	}
}

func run(ctx context.Context, name string, args ...string) error {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %s: %w", name, strings.TrimSpace(string(out)), err)
	}
	return nil
}
