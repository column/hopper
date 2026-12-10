// Package fakecrit builds a stand-in for the crit CLI: its blocking review
// client serves a comment and finish API on loopback, and status and comments
// print what crit's --json does. State lives in $FAKECRIT_DIR, one file per
// working directory, and every call's arguments are logged there.
package fakecrit

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
)

// Build compiles fakecrit into dir as "crit", so a PATH with dir first runs it.
func Build(dir string) (string, error) {
	bin := filepath.Join(dir, "crit")
	out, err := exec.Command("go", "build", "-o", bin, "github.com/column/hopper/internal/testkit/fakecrit/cmd/fakecrit").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("go build fakecrit: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return bin, nil
}
