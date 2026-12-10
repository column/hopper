//go:build hopper_e2e

package tailnet

import "context"

// The end-to-end tests' fake tailnets have no DNS, so every host resolves.
// Only the e2e build of hopper carries this.
func init() { hostLookup = func(context.Context, string) error { return nil } }
