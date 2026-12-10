package web

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

const (
	openTimeout = 10 * time.Second
	macChrome   = "/Applications/Google Chrome.app"
	// chromeAppsDir is where Chrome on macOS puts the app shim of each web
	// app installed from it, under the user's home.
	chromeAppsDir = "Applications/Chrome Apps.localized"
	// shimURLKey is the app's start URL in a shim's Info.plist.
	shimURLKey = "CrAppModeShortcutURL"
)

// window opens the page. Its fields are seams for tests.
type window struct {
	goos    string
	appsDir string
	chrome  string
	run     func(ctx context.Context, name string, args ...string) error
	output  func(ctx context.Context, name string, args ...string) ([]byte, error)
}

func newWindow() window {
	w := window{goos: runtime.GOOS, chrome: macChrome, run: run, output: output}
	if home, err := os.UserHomeDir(); err == nil {
		w.appsDir = filepath.Join(home, chromeAppsDir)
	}
	return w
}

// OpenWindow opens the hopper app when Chrome has installed it from this
// page's origin. Otherwise it opens the page as a Chrome app window, without
// tabs or an address bar, so the page's keys are not taken by the browser.
// Without Chrome it opens the default browser.
func OpenWindow(ctx context.Context, pageURL string) error {
	return newWindow().open(ctx, pageURL)
}

// InstalledApp is the hopper app Chrome installed from pageURL's origin, or
// "" when there is none.
func InstalledApp(ctx context.Context, pageURL string) string {
	return newWindow().installedApp(ctx, pageURL)
}

func (w window) open(ctx context.Context, pageURL string) error {
	ctx, cancel := context.WithTimeout(ctx, openTimeout)
	defer cancel()
	if w.goos != "darwin" {
		return w.run(ctx, "xdg-open", pageURL)
	}
	if app := w.installedApp(ctx, pageURL); app != "" {
		return w.run(ctx, "open", app)
	}
	if _, err := os.Stat(w.chrome); err == nil {
		return w.run(ctx, "open", "-na", w.chrome, "--args", "--app="+pageURL)
	}
	return w.run(ctx, "open", pageURL)
}

// installedApp finds the shim whose start URL has pageURL's origin. The
// shim's name is the app's, which Ben could change, and an app installed
// from another port is another page, so the URL decides.
func (w window) installedApp(ctx context.Context, pageURL string) string {
	if w.goos != "darwin" || w.appsDir == "" {
		return ""
	}
	page, err := url.Parse(pageURL)
	if err != nil {
		return ""
	}
	shims, err := filepath.Glob(filepath.Join(w.appsDir, "*.app"))
	if err != nil {
		return ""
	}
	slices.Sort(shims)
	for _, shim := range shims {
		start, err := w.shimURL(ctx, filepath.Join(shim, "Contents", "Info.plist"))
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				slog.Debug("read app shim", "shim", shim, "err", err)
			}
			continue
		}
		u, err := url.Parse(start)
		if err == nil && u.Scheme == page.Scheme && u.Host == page.Host {
			return shim
		}
	}
	return ""
}

// shimURL reads the start URL from a shim's Info.plist. Chrome writes XML;
// a binary plist is converted with plutil first.
func (w window) shimURL(ctx context.Context, path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if bytes.HasPrefix(data, []byte("bplist")) {
		if data, err = w.output(ctx, "plutil", "-convert", "xml1", "-o", "-", path); err != nil {
			return "", err
		}
	}
	return plistString(data, shimURLKey)
}

// plistString is the string value of key in an XML plist's top-level dict.
func plistString(data []byte, key string) (string, error) {
	d := xml.NewDecoder(bytes.NewReader(data))
	d.Strict = false
	depth := 0
	var last, text string
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			return "", fmt.Errorf("plist has no %s", key)
		}
		if err != nil {
			return "", fmt.Errorf("parse plist: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			text = ""
		case xml.CharData:
			text += string(t)
		case xml.EndElement:
			depth--
			// plist > dict > key|string is depth 2 once the element closes.
			if depth != 2 {
				continue
			}
			switch t.Name.Local {
			case "key":
				last = strings.TrimSpace(text)
			case "string":
				if last == key {
					return strings.TrimSpace(text), nil
				}
				last = ""
			default:
				last = ""
			}
		}
	}
}

func run(ctx context.Context, name string, args ...string) error {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %s: %w", name, strings.TrimSpace(string(out)), err)
	}
	return nil
}

func output(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s: %s: %w", name, strings.TrimSpace(stderr.String()), err)
	}
	return out, nil
}
