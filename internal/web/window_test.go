package web

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const pageURL = "http://127.0.0.1:58771/?key=k"

type windowHarness struct {
	w      window
	ran    [][]string
	output [][]string
}

func newWindowHarness(t *testing.T) *windowHarness {
	t.Helper()
	dir := t.TempDir()
	h := &windowHarness{}
	h.w = window{
		goos:    "darwin",
		appsDir: filepath.Join(dir, "Applications", "Chrome Apps.localized"),
		chrome:  filepath.Join(dir, "Google Chrome.app"),
		run: func(_ context.Context, name string, args ...string) error {
			h.ran = append(h.ran, append([]string{name}, args...))
			return nil
		},
		output: func(_ context.Context, name string, args ...string) ([]byte, error) {
			h.output = append(h.output, append([]string{name}, args...))
			return []byte(shimPlist("http://127.0.0.1:58771/")), nil
		},
	}
	if err := os.MkdirAll(h.w.chrome, 0o755); err != nil {
		t.Fatal(err)
	}
	return h
}

func shimPlist(start string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleName</key>
	<string>hopper</string>
	<key>CrAppModeShortcutID</key>
	<string>abcdefghijklmnop</string>
	<key>CrAppModeShortcutURL</key>
	<string>` + start + `</string>
	<key>LSEnvironment</key>
	<dict>
		<key>CrAppModeShortcutURL</key>
		<string>http://127.0.0.1:1/</string>
	</dict>
</dict>
</plist>
`
}

func (h *windowHarness) addShim(t *testing.T, name, plist string) string {
	t.Helper()
	shim := filepath.Join(h.w.appsDir, name+".app")
	if err := os.MkdirAll(filepath.Join(shim, "Contents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shim, "Contents", "Info.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
	return shim
}

func TestOpenWindowOpensTheInstalledAppForThePage(t *testing.T) {
	h := newWindowHarness(t)
	h.addShim(t, "Linear", shimPlist("https://linear.app/"))
	h.addShim(t, "hopper (old port)", shimPlist("http://127.0.0.1:41234/"))
	shim := h.addShim(t, "hopper", shimPlist("http://127.0.0.1:58771/"))

	if got := h.w.installedApp(context.Background(), pageURL); got != shim {
		t.Errorf("installedApp = %q, want %q", got, shim)
	}
	if err := h.w.open(context.Background(), pageURL); err != nil {
		t.Fatal(err)
	}
	if want := [][]string{{"open", shim}}; !slices.EqualFunc(h.ran, want, slices.Equal) {
		t.Errorf("ran %q, want %q", h.ran, want)
	}
}

func TestOpenWindowFallsBackToAChromeAppWindow(t *testing.T) {
	tests := []struct {
		name  string
		shims map[string]string
	}{
		{"no apps folder", nil},
		{"only other apps", map[string]string{"Linear": shimPlist("https://linear.app/")}},
		{"hopper from another port", map[string]string{"hopper": shimPlist("http://127.0.0.1:41234/")}},
		{"a shim with no start URL", map[string]string{"hopper": "<plist><dict><key>CFBundleName</key><string>hopper</string></dict></plist>"}},
		{"a shim that is not a plist", map[string]string{"hopper": "not a plist <"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newWindowHarness(t)
			for name, plist := range tt.shims {
				h.addShim(t, name, plist)
			}
			if got := h.w.installedApp(context.Background(), pageURL); got != "" {
				t.Errorf("installedApp = %q, want none", got)
			}
			if err := h.w.open(context.Background(), pageURL); err != nil {
				t.Fatal(err)
			}
			want := [][]string{{"open", "-na", h.w.chrome, "--args", "--app=" + pageURL}}
			if !slices.EqualFunc(h.ran, want, slices.Equal) {
				t.Errorf("ran %q, want %q", h.ran, want)
			}
		})
	}
}

func TestOpenWindowReadsABinaryShimPlistWithPlutil(t *testing.T) {
	h := newWindowHarness(t)
	shim := h.addShim(t, "hopper", "bplist00 binary")
	if got := h.w.installedApp(context.Background(), pageURL); got != shim {
		t.Errorf("installedApp = %q, want %q", got, shim)
	}
	if len(h.output) != 1 || h.output[0][0] != "plutil" || !strings.HasSuffix(h.output[0][len(h.output[0])-1], "Info.plist") {
		t.Errorf("converted with %q, want plutil on the shim's Info.plist", h.output)
	}
}

func TestOpenWindowWithoutChromeOrOffMacOS(t *testing.T) {
	h := newWindowHarness(t)
	if err := os.Remove(h.w.chrome); err != nil {
		t.Fatal(err)
	}
	if err := h.w.open(context.Background(), pageURL); err != nil {
		t.Fatal(err)
	}
	h.w.goos = "linux"
	h.addShim(t, "hopper", shimPlist("http://127.0.0.1:58771/"))
	if err := h.w.open(context.Background(), pageURL); err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"open", pageURL}, {"xdg-open", pageURL}}
	if !slices.EqualFunc(h.ran, want, slices.Equal) {
		t.Errorf("ran %q, want %q", h.ran, want)
	}
}
