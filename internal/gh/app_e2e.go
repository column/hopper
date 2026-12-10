//go:build hopper_e2e

package gh

import "os"

// The end-to-end tests serve a fake GitHub API and name it here. Only the
// e2e build of hopper carries this.
func init() {
	if u := os.Getenv("HOPPER_E2E_GITHUB_API"); u != "" {
		apiURL = u
	}
}
