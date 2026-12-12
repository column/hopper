// Command seedplans adds planseed's plans to a stopped scratch daemon's
// store: seedplans <hopper.db> <repo>.
package main

import (
	"context"
	"errors"
	"log/slog"
	"os"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/testkit/planseed"
)

func main() {
	if err := run(); err != nil {
		slog.Error("seedplans", "err", err)
		os.Exit(1)
	}
}

func run() (err error) {
	if len(os.Args) != 3 {
		return errors.New("usage: seedplans <hopper.db> <repo>")
	}
	ctx := context.Background()
	st, err := store.Open(ctx, os.Args[1])
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, st.Close()) }()
	return planseed.Seed(ctx, st, os.Args[2])
}
