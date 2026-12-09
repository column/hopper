// Command fakeagent stands in for an agent harness in tests; see package fakeagent.
package main

import (
	"os"

	"github.com/column/hopper/internal/testkit/fakeagent"
)

func main() {
	os.Exit(fakeagent.Main(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
