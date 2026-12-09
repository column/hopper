package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/client"
	"github.com/column/hopper/internal/web"
)

const (
	upStateFile     = "up.json"
	cursorsFile     = "client.db"
	defaultPageAddr = "127.0.0.1:0"
)

var upCmd = &cobra.Command{
	Use:   "up",
	Short: "Run the laptop client and open its window",
	Long: `Run the laptop client in the foreground: follow the daemon's events, serve the
page on 127.0.0.1 and open it as an app window. SIGINT or SIGTERM stops it.

Pair first with the daemon's address and a token from 'hopper pair':

  hopper up --pair http://127.0.0.1:7467 <token>

That writes $HOPPER_HOME/client.json (mode 0600). While one hopper up runs,
another only opens its window again.`,
	Args: func(cmd *cobra.Command, args []string) error {
		if pair, _ := cmd.Flags().GetBool("pair"); pair {
			return cobra.ExactArgs(2)(cmd, args)
		}
		return cobra.NoArgs(cmd, args)
	},
	RunE: func(cmd *cobra.Command, args []string) error {
		home, err := homeDir()
		if err != nil {
			return err
		}
		if pair, _ := cmd.Flags().GetBool("pair"); pair {
			return pairClient(cmd.Context(), home, args[0], args[1])
		}
		addr, _ := cmd.Flags().GetString("listen")
		noWindow, _ := cmd.Flags().GetBool("no-window")
		ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		return runUp(ctx, home, addr, !noWindow)
	},
}

func pairClient(
	ctx context.Context,
	home, rawURL, token string,
) error {
	cfg, err := client.NewConfig(rawURL, token)
	if err != nil {
		return err
	}
	if _, err := client.NewDaemon(cfg).LastSeq(ctx); err != nil {
		return fmt.Errorf("check the pairing: %w", err)
	}
	if err := client.SaveConfig(home, cfg); err != nil {
		return err
	}
	fmt.Printf("Paired with %s. Run `hopper up` to open the page.\n", cfg.URL)
	return nil
}

// upState lets a second `hopper up` reopen the running one's window.
type upState struct {
	PID int    `json:"pid"`
	URL string `json:"url"`
}

func runUp(
	ctx context.Context,
	home, addr string,
	openWindow bool,
) error {
	cfg, err := client.LoadConfig(home)
	if errors.Is(err, client.ErrNotPaired) {
		return fmt.Errorf("%w; run `hopper pair` on the daemon's machine, then `hopper up --pair <daemon url> <token>` here", err)
	}
	if err != nil {
		return err
	}
	cursors, err := client.OpenCursors(ctx, filepath.Join(home, cursorsFile))
	if errors.Is(err, client.ErrClientRunning) {
		return reopenWindow(ctx, home)
	}
	if err != nil {
		return err
	}
	defer func() {
		if err := cursors.Close(); err != nil {
			slog.Error("close cursors", "err", err)
		}
	}()

	ln, err := listenLoopback(addr)
	if err != nil {
		return err
	}
	assets, err := web.Assets()
	if err != nil {
		return err
	}
	daemon := client.NewDaemon(cfg)
	hub := web.NewHub()
	srv, err := web.New(ln.Addr().String(), daemon.Relay, hub, assets)
	if err != nil {
		ln.Close()
		return err
	}
	follower := client.NewFollower(daemon, cursors, hub.Apply, hub.SetLink)

	statePath := filepath.Join(home, upStateFile)
	state, err := json.Marshal(upState{PID: os.Getpid(), URL: srv.LaunchURL()})
	if err != nil {
		ln.Close()
		return fmt.Errorf("encode %s: %w", upStateFile, err)
	}
	if err := client.WritePrivateFile(statePath, state); err != nil {
		ln.Close()
		return err
	}
	defer os.Remove(statePath)

	ctx, cancel := context.WithCancel(ctx)
	var running sync.WaitGroup
	defer func() {
		cancel()
		running.Wait()
	}()
	loops := map[string]func(context.Context) error{
		"page server":     func(ctx context.Context) error { return srv.Serve(ctx, ln) },
		"daemon follower": follower.Run,
	}
	for name, run := range loops {
		running.Go(func() {
			if err := run(ctx); err != nil {
				slog.Error("hopper up loop stopped", "loop", name, "err", err)
				cancel()
			}
		})
	}

	slog.Info("hopper up started", "version", version, "pid", os.Getpid(), "page", "http://"+ln.Addr().String(), "daemon", cfg.URL)
	fmt.Printf("The page: %s\n", srv.LaunchURL())
	if openWindow {
		if err := web.OpenWindow(ctx, srv.LaunchURL()); err != nil {
			slog.Warn("could not open the app window; open the page link instead", "err", err)
		}
	}
	<-ctx.Done()
	slog.Info("hopper up stopping")
	return nil
}

func reopenWindow(ctx context.Context, home string) error {
	path := filepath.Join(home, upStateFile)
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("%w, but its %s cannot be read: %w", client.ErrClientRunning, path, err)
	}
	var state upState
	if err := json.Unmarshal(data, &state); err != nil {
		return fmt.Errorf("decode %s: %w", path, err)
	}
	fmt.Printf("hopper up is already running (pid %d); opening its window.\n", state.PID)
	return web.OpenWindow(ctx, state.URL)
}

func listenLoopback(addr string) (net.Listener, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("--listen %q: %w", addr, err)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("--listen must be a loopback IP address such as 127.0.0.1, not %q", host)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("listen on %s: %w", addr, err)
	}
	return ln, nil
}

func init() {
	upCmd.Flags().Bool("pair", false, "Save the daemon's URL and pairing token: hopper up --pair <url> <token>")
	upCmd.Flags().String("listen", defaultPageAddr, "Serve the page at this loopback address")
	upCmd.Flags().Bool("no-window", false, "Print the page link without opening a window")
	rootCmd.AddCommand(upCmd)
}
