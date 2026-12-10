// Command gh is the fake GitHub CLI; see package fakegh.
package main

import (
	"os"

	"github.com/column/hopper/internal/testkit/fakegh"
)

func main() {
	os.Exit(fakegh.Main(os.Args[1:], os.Stdout, os.Stderr))
}
