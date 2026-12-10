package workflow

import (
	"fmt"
	"os"
	"testing"

	"github.com/column/hopper/internal/testkit/gitorigin"
)

func TestMain(m *testing.M) {
	if err := gitorigin.Isolate(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}
