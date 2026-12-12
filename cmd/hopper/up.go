package main

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/approve"
	"github.com/column/hopper/internal/client"
	"github.com/column/hopper/internal/forward"
	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/runlog"
	"github.com/column/hopper/internal/site"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/tailnet"
	"github.com/column/hopper/internal/web"
)

const (
	upStateFile      = "up.json"
	cursorsFile      = "client.db"
	runsDir          = "runs"
	planKeyFile      = "plan.key"
	bastionDir       = "bastion"
	switchRecordFile = "tailnet-switch.json"
	settingsFile     = "settings.json"
	defaultPageAddr  = "127.0.0.1:0"
)

var upCmd = &cobra.Command{
	Use:   "up",
	Short: "Run the laptop client and open its window",
	Long: `Run the laptop client in the foreground: follow the daemon's events, serve the
page on 127.0.0.1 and open it as an app window. SIGINT or SIGTERM stops it.

Pair first with the daemon's address and a token from 'hopper pair':

  hopper up --pair http://127.0.0.1:7467 -- <token>

That writes $HOPPER_HOME/client.json (mode 0600). While one hopper up runs,
another only opens its window again, or with --no-window prints its link
and opens nothing. The page keeps its port and key across
restarts ($HOPPER_HOME/page.json), so a window left open reconnects.`,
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
		err = runUp(ctx, home, addr, !noWindow)
		if errors.Is(err, errRestart) {
			exe, exeErr := upExecutable()
			if exeErr != nil {
				return exeErr
			}
			return reexec(exe)
		}
		return err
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
	if old, err := client.LoadConfig(home); err == nil {
		cfg.PCIAllowlist = old.PCIAllowlist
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

// runUp serves the page at addr, or with addr empty on the last run's port.
func runUp(
	ctx context.Context,
	home, addr string,
	openWindow bool,
) error {
	cfg, err := client.LoadConfig(home)
	if errors.Is(err, client.ErrNotPaired) {
		return fmt.Errorf("%w; run `hopper pair` on the daemon's machine, then `hopper up --pair <daemon url> -- <token>` here", err)
	}
	if err != nil {
		return err
	}
	cursors, err := client.OpenCursors(ctx, filepath.Join(home, cursorsFile))
	if errors.Is(err, client.ErrClientRunning) {
		return reopenWindow(ctx, home, openWindow)
	}
	if err != nil {
		return err
	}
	defer func() {
		if err := cursors.Close(); err != nil {
			slog.Error("close cursors", "err", err)
		}
	}()

	ln, page, err := listenPage(home, addr)
	if err != nil {
		return err
	}
	assets, err := web.Assets()
	if err != nil {
		return err
	}
	daemon := client.NewDaemon(cfg)
	hub := web.NewHub()
	tailscale := tailnet.New()
	var asks *askReporter
	// runs is set before the bastion's loop starts, which is the only
	// caller of Granted.
	var runs *approve.Service
	bastion := site.NewBastion(site.BastionConfig{
		Dir: filepath.Join(home, bastionDir),
		Changed: func(st site.BastionStatus) {
			hub.Bastion(st)
			asks.Wake()
		},
		Granted: func() bool { return runs.LiveGrant(run.SiteBastion) },
	})
	sites := []site.Site{site.NewLaptop(tailscale), site.NewPCI(tailscale), bastion, site.NewProxy(proxyURL(), tailscale)}
	runs, reporter, err := openRuns(ctx, home, cfg, cursors.DB(), daemon, sites, tailscale, hub, func() { asks.Wake() })
	if err != nil {
		ln.Close()
		return err
	}
	asks = newAskReporter(runs, bastion, daemon.SetAsks)
	boxes := forward.New(daemon.DialBoxPort, daemon.LinkedBoxPorts)
	srv, err := web.New(ln.Addr().String(), page.Key, daemon.Relay, runs, daemon.DialTerm, bastion, boxes, hub, assets)
	if err != nil {
		ln.Close()
		return err
	}
	follower := client.NewFollower(daemon, cursors,
		func(ctx context.Context, e store.Event) error {
			if affectsRuns(e.Type) {
				runs.Wake()
			}
			if affectsLinks(e.Type) {
				boxes.Wake(e.TaskID)
			}
			return hub.Apply(ctx, e)
		},
		func(l client.Link) {
			if l.Connected {
				runs.Wake()
				reporter.Wake()
				asks.Wake()
				boxes.WakeAll()
			}
			hub.SetLink(l)
		},
	)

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

	exe, err := upExecutable()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	var restarting atomic.Bool
	updates := &updater{
		own:     api.Build{Version: version, Commit: commit},
		exe:     exe,
		daemon:  daemon.Build,
		quiesce: runs.Quiesce,
		fetch:   fetchFromDaemon(daemon),
		commit:  builtCommit,
		show:    hub.SetUpdate,
		restart: func() { restarting.Store(true); cancel() },
		now:     time.Now,
	}
	var running sync.WaitGroup
	defer func() {
		cancel()
		running.Wait()
	}()
	loops := map[string]func(context.Context) error{
		"page server":     func(ctx context.Context) error { return srv.Serve(ctx, ln) },
		"daemon follower": follower.Run,
		"runs":            runs.Run,
		"run reporter":    reporter.Run,
		"ask reporter":    asks.Run,
		"bastion":         bastion.Run,
		"box ports":       boxes.Run,
		"updater":         updates.Run,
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
	printAppNote(ctx, srv.LaunchURL())
	if openWindow {
		if err := openAppWindow(ctx, srv.LaunchURL()); err != nil {
			slog.Warn("could not open the app window; open the page link instead", "err", err)
		}
	}
	<-ctx.Done()
	if restarting.Load() {
		return errRestart
	}
	slog.Info("hopper up stopping")
	return nil
}

// upExecutable is the binary hopper up runs from, with links resolved, so
// an update replaces the file itself.
func upExecutable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("find hopper's binary: %w", err)
	}
	return filepath.EvalSymlinks(exe)
}

// openRuns sets up the laptop's runs: the approval and run log tables beside
// the cursor, the sites, the tailnet switching for the laptop's sites, and
// the reporter. A step an earlier hopper up left running is marked unknown
// before anything new can start, and a tailnet switch it left in place is
// undone as Run starts. The hub hears whenever a run or the tailnet changes.
func openRuns(
	ctx context.Context,
	home string,
	cfg client.Config,
	db *sql.DB,
	daemon *client.Daemon,
	sites []site.Site,
	tailscale *tailnet.Client,
	hub *web.Hub,
	changed func(),
) (*approve.Service, *runlog.Reporter, error) {
	log := runlog.New(db)
	plans, err := run.LoadPlanSealer(filepath.Join(home, planKeyFile))
	if err != nil {
		return nil, nil, err
	}
	reporter := runlog.NewReporter(log, daemon.ReportStep, daemon.SaveRunFile, plans)
	runs := approve.New(approve.Config{
		DB:      db,
		Log:     log,
		Daemon:  daemon,
		Sites:   sites,
		RunsDir: filepath.Join(home, runsDir),
		Plans:   plans,
		Changed: func() {
			reporter.Wake()
			hub.RunsChanged()
			changed()
		},
		Tailscale:      tailscale,
		SwitchRecord:   filepath.Join(home, switchRecordFile),
		Settings:       filepath.Join(home, settingsFile),
		TailnetChanged: hub.SetTailnet,
		PCIAllowlist:   cfg.PCIAllowlist,
		GrantsChanged:  hub.GrantsChanged,
	})
	if err := runs.Recover(ctx); err != nil {
		return nil, nil, fmt.Errorf("recover runs from the last hopper up: %w", err)
	}
	return runs, reporter, nil
}

// proxyURL is internalappsproxy, or HOPPER_PROXY_URL to try http steps
// against a local stand-in. The card shows the full URL either way.
func proxyURL() string {
	return cmp.Or(os.Getenv("HOPPER_PROXY_URL"), site.DefaultProxyURL)
}

func affectsRuns(t store.EventType) bool {
	return strings.HasPrefix(string(t), "request.") || strings.HasPrefix(string(t), "run.")
}

// affectsLinks is an event that may remove a task's link or close it, which
// ends the forwards of its box ports.
func affectsLinks(t store.EventType) bool {
	return t == store.EventLinkRemoved || strings.HasPrefix(string(t), "task.")
}

// openAppWindow and installedApp are web's, swapped in tests.
var (
	openAppWindow = web.OpenWindow
	installedApp  = web.InstalledApp
)

func printAppNote(ctx context.Context, pageURL string) {
	if note := appNote(runtime.GOOS, installedApp(ctx, pageURL), pageURL); note != "" {
		fmt.Println(note)
	}
}

// appNote says whether Chrome has installed the page as the hopper app, which
// hopper up opens in place of a plain window, and how to install it.
func appNote(goos, app, pageURL string) string {
	if app != "" {
		return "The hopper app is installed: " + app
	}
	if goos != "darwin" {
		return ""
	}
	page := pageURL
	if u, err := url.Parse(pageURL); err == nil {
		page = u.Scheme + "://" + u.Host + "/"
	}
	return "To make hopper its own app, open " + page + " in a Chrome tab and click Install hopper in the address bar. The next hopper up opens it."
}

// reopenWindow points at the running hopper up's page: it opens its window,
// or with openWindow false only prints the link.
func reopenWindow(ctx context.Context, home string, openWindow bool) error {
	path := filepath.Join(home, upStateFile)
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("%w, but its %s cannot be read: %w", client.ErrClientRunning, path, err)
	}
	var state upState
	if err := json.Unmarshal(data, &state); err != nil {
		return fmt.Errorf("decode %s: %w", path, err)
	}
	if !openWindow {
		fmt.Printf("hopper up is already running (pid %d). The page: %s\n", state.PID, state.URL)
		return nil
	}
	fmt.Printf("hopper up is already running (pid %d); opening its window.\n", state.PID)
	printAppNote(ctx, state.URL)
	return openAppWindow(ctx, state.URL)
}

// listenPage listens where the page should be served and returns the page
// to keep for next time. With no addr it reuses the last run's port and key,
// so a window left open reconnects; if that port is taken it takes another
// and says so, and that window needs the new link.
func listenPage(home, addr string) (net.Listener, client.Page, error) {
	page, err := client.LoadPage(home)
	if err != nil {
		slog.Warn("starting the page afresh", "err", err)
		page = client.Page{}
	}
	if page.Key == "" {
		if page.Key, err = web.NewKey(); err != nil {
			return nil, page, err
		}
	}
	var ln net.Listener
	switch {
	case addr != "":
		ln, err = listenLoopback(addr)
	case page.Port != 0:
		ln, err = listenLoopback(net.JoinHostPort("127.0.0.1", strconv.Itoa(page.Port)))
		if err != nil {
			slog.Warn("the page's last port is taken; serving it on another", "port", page.Port, "err", err)
			fmt.Printf("Port %d, where the page was last time, is taken. Open the new link below; a window on the old port will not reconnect.\n", page.Port)
			ln, err = listenLoopback(defaultPageAddr)
		}
	default:
		ln, err = listenLoopback(defaultPageAddr)
	}
	if err != nil {
		return nil, page, err
	}
	page.Port = ln.Addr().(*net.TCPAddr).Port
	if err := client.SavePage(home, page); err != nil {
		ln.Close()
		return nil, page, err
	}
	return ln, page, nil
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
	upCmd.Flags().Bool("pair", false, "Save the daemon's URL and pairing token: hopper up --pair <url> -- <token>")
	upCmd.Flags().String("listen", "", "Serve the page at this loopback address (default: the port it had last time, else a free one)")
	upCmd.Flags().Bool("no-window", false, "Print the page link without opening a window")
	rootCmd.AddCommand(upCmd)
}
