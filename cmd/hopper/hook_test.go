package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestShellOptionsLetAnUnmatchedGlobThrough(t *testing.T) {
	env := filepath.Join(t.TempDir(), "sessionstart-hook-0.sh")
	for range 2 {
		if err := writeShellOptions(env); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(env)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), shellOptions); n != 1 {
		t.Errorf("env file has the options %d times, want once:\n%s", n, data)
	}
	if err := writeShellOptions(""); err != nil {
		t.Errorf("no env file: %v", err)
	}
	for _, sh := range []string{"zsh", "bash", "sh"} {
		if _, err := exec.LookPath(sh); err != nil {
			continue
		}
		out, err := exec.Command(sh, "-c", ". "+env+"; echo /no-such-dir-*.go").CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != "/no-such-dir-*.go" {
			t.Errorf("%s: %q, %v; want the glob passed through", sh, out, err)
		}
	}
}
