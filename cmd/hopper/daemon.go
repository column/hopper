package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/session"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/tmux"
	"github.com/column/hopper/internal/workflow"
)

const tmuxSocket = "hopper"

var daemonCmd = &cobra.Command{
	Use:   "daemon",
	Short: "Run the hopper daemon in the foreground",
	Long: `Run the hopper daemon in the foreground.

The daemon keeps its database and socket in $HOPPER_HOME (default ~/.hopper).
Only one daemon can use a home directory at a time. SIGINT or SIGTERM stops it.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		return runDaemon(ctx)
	},
}

func runDaemon(ctx context.Context) error {
	home, err := homeDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", home, err)
	}

	dbPath := filepath.Join(home, "hopper.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer func() {
		if err := st.Close(); err != nil {
			slog.Error("close store", "err", err)
		}
	}()

	hopperBin, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find hopper binary: %w", err)
	}
	runner := session.NewTmuxRunner(tmux.New(tmuxSocket), home, hopperBin)
	var sessions *session.Service
	flow := workflow.New(st, func(ctx context.Context, id, msg string) (int, error) {
		return sessions.Send(ctx, id, msg)
	})
	sessions = session.NewService(st, runner, flow)

	ctx, cancel := context.WithCancel(ctx)
	var loops sync.WaitGroup
	defer func() {
		cancel()
		loops.Wait()
	}()
	for name, run := range map[string]func(context.Context) error{
		"tmux runner":      runner.Run,
		"session recorder": sessions.Run,
	} {
		loops.Go(func() {
			if err := run(ctx); err != nil {
				slog.Error("daemon loop stopped", "loop", name, "err", err)
				cancel()
			}
		})
	}

	sock := filepath.Join(home, "hopper.sock")
	slog.Info("daemon started", "version", version, "pid", os.Getpid(), "db", dbPath, "socket", sock, "tmux_socket", tmuxSocket)
	if err := api.New(st, sessions, flow).Serve(ctx, sock); err != nil {
		return fmt.Errorf("serve api: %w", err)
	}
	slog.Info("daemon stopped")
	return nil
}

func init() {
	rootCmd.AddCommand(daemonCmd)
}
