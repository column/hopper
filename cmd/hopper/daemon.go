package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/crit"
	"github.com/column/hopper/internal/gh"
	"github.com/column/hopper/internal/ghwatch"
	"github.com/column/hopper/internal/harness"
	"github.com/column/hopper/internal/httpapi"
	"github.com/column/hopper/internal/ingest"
	"github.com/column/hopper/internal/linear"
	"github.com/column/hopper/internal/session"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/tailscale"
	"github.com/column/hopper/internal/tmux"
	"github.com/column/hopper/internal/workflow"
)

const (
	tmuxSocket    = "hopper"
	devListenAddr = "127.0.0.1:7467"
	tailnetHost   = "tailnet"
)

var daemonCmd = &cobra.Command{
	Use:   "daemon",
	Short: "Run the hopper daemon in the foreground",
	Long: `Run the hopper daemon in the foreground.

The daemon keeps its database and socket in $HOPPER_HOME (default ~/.hopper).
Only one daemon can use a home directory at a time. SIGINT or SIGTERM stops it.

--listen also serves the HTTP API for the laptop client at that address (on
the devbox, its tailnet address). Callers need the token from 'hopper pair' and
must be --owner on an untagged tailnet node. A host of "` + tailnetHost + `" (--listen
` + tailnetHost + `:7467) is this node's tailnet IPv4 address, looked up at start. --dev
skips the tailnet check and listens on localhost only (default ` + devListenAddr + `).

--config is the YAML file of repos, the concurrency cap and the rest, read once
at start (default ` + config.DefaultPath + `). A missing file means the defaults
and no repos; an unknown key stops the daemon.

--harness <name>=<command> replaces the command a harness is launched with
(its binary and any fixed flags, split at spaces), over the config's
harness.<name>.command; hopper still adds its own flags. --tmux-server runs
sessions on a tmux server of that name (tmux -L), so a scratch daemon keeps
its sessions apart from the real one's.

LINEAR_API_KEY in the daemon's environment turns on Linear: tracked parents'
Todo tickets become tasks every linear.poll, a started task's ticket moves to
In Progress, agents read tickets with 'hopper ticket', and quick tasks and
promoted chats file their issues. Without it, none of that happens.
--linear-url sends Linear calls elsewhere, such as to a fake.

With github.app_id and github.app_key in the config, the daemon reads PRs
(state, checks, reviews, review requests) through that GitHub App: it mints an
installation token from the key and keeps it in this process, out of every
session's environment and every log. Writes, and every gh an agent runs, use
the gh login. Without them, reads use the gh login too.

With spare.repos set in the config, one chat in each of those repos is kept
started and idle, so 'hopper chat new' (or the page) opens it at once.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		if check, _ := cmd.Flags().GetBool("check-config"); check {
			configPath, _ := cmd.Flags().GetString("config")
			if _, err := config.Load(configPath); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s: ok\n", configPath)
			return nil
		}
		listen, _ := cmd.Flags().GetString("listen")
		dev, _ := cmd.Flags().GetBool("dev")
		owner, _ := cmd.Flags().GetString("owner")
		addr, err := httpListenAddr(listen, dev, owner)
		if err != nil {
			return err
		}
		configPath, _ := cmd.Flags().GetString("config")
		cfg, err := config.Load(configPath)
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		if addr, err = resolveTailnetHost(ctx, addr, tailscale.New().IPv4); err != nil {
			return err
		}
		harnessFlags, _ := cmd.Flags().GetStringArray("harness")
		commands, err := harnessCommands(harnessFlags, cfg)
		if err != nil {
			return err
		}
		tmuxServer, _ := cmd.Flags().GetString("tmux-server")
		if tmuxServer == "" {
			return errors.New("--tmux-server cannot be empty")
		}
		sessions := sessionConfig{tmuxServer: tmuxServer, commands: commands}
		linearURL, _ := cmd.Flags().GetString("linear-url")
		lin := linearClient(os.Getenv("LINEAR_API_KEY"), linearURL)
		cfgFile, err := config.ResolvePath(configPath)
		if err != nil {
			return err
		}
		return runDaemon(ctx, cfg, cfgFile, addr, httpapi.Config{Dev: dev, Owner: owner, Build: api.Build{Version: version, Commit: commit}, LaptopBuild: laptopBuildPath()}, sessions, lin)
	},
}

// githubReader is what answers the daemon's reads of GitHub: the App when
// one is configured, else the gh login. Writes always use the gh login.
func githubReader(app config.GitHubApp) (gh.Runner, error) {
	if app.ID == 0 {
		return gh.CLI{}, nil
	}
	a, err := gh.LoadApp(app.ID, app.Org, app.Key)
	if err != nil {
		return nil, fmt.Errorf("github.app_key: %w", err)
	}
	slog.Info("reading GitHub through the App", "app_id", app.ID, "org", app.Org)
	return gh.AppReader{App: a}, nil
}

type sessionConfig struct {
	tmuxServer string
	commands   map[string][]string
}

// harnessCommands is each harness's command: a --harness flag's, or else the
// config's harness.<name>.command.
func harnessCommands(values []string, cfg config.Config) (map[string][]string, error) {
	commands, err := parseHarnessCommands(values)
	if err != nil {
		return nil, err
	}
	for _, name := range harness.Names() {
		if _, set := commands[name]; set {
			continue
		}
		if h, ok := cfg.Harness(name); ok {
			commands[name] = h.Command()
		}
	}
	return commands, nil
}

// linearClient is nil without a key.
func linearClient(key, url string) *linear.Client {
	if strings.TrimSpace(key) == "" {
		return nil
	}
	c := linear.New(strings.TrimSpace(key))
	c.URL = url
	return c
}

// parseHarnessCommands reads --harness <name>=<command> values.
func parseHarnessCommands(values []string) (map[string][]string, error) {
	commands := map[string][]string{}
	for _, v := range values {
		name, command, ok := strings.Cut(v, "=")
		argv := strings.Fields(command)
		if !ok || len(argv) == 0 {
			return nil, fmt.Errorf("--harness %q: want <name>=<command>", v)
		}
		if _, err := harness.Lookup(name); err != nil {
			return nil, fmt.Errorf("--harness %q: %w", v, err)
		}
		if _, dup := commands[name]; dup {
			return nil, fmt.Errorf("--harness %s is given twice", name)
		}
		commands[name] = argv
	}
	return commands, nil
}

// httpListenAddr returns "" when the daemon serves only its socket.
func httpListenAddr(listen string, dev bool, owner string) (string, error) {
	if !dev {
		if listen != "" && owner == "" {
			return "", errors.New("--listen needs --owner, the tailnet login allowed to call the daemon (or --dev for local work)")
		}
		return listen, nil
	}
	if listen == "" {
		return devListenAddr, nil
	}
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return "", fmt.Errorf("--listen %q: %w", listen, err)
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return "", fmt.Errorf("--dev listens on localhost only, not %s", host)
	}
	return listen, nil
}

// resolveTailnetHost replaces the host "tailnet" with this node's tailnet
// address, which changes when the devbox is relaunched.
func resolveTailnetHost(
	ctx context.Context,
	addr string,
	tailnetIPv4 func(context.Context) (string, error),
) (string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host != tailnetHost {
		return addr, nil
	}
	ip, err := tailnetIPv4(ctx)
	if err != nil {
		return "", fmt.Errorf("find the tailnet address for --listen %s: %w", addr, err)
	}
	return net.JoinHostPort(ip, port), nil
}

func runDaemon(
	ctx context.Context,
	cfg config.Config,
	cfgFile string,
	httpAddr string,
	httpCfg httpapi.Config,
	sessionCfg sessionConfig,
	lin *linear.Client,
) error {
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
	if err := tmux.EnsureTmpDir(); err != nil {
		return err
	}
	ghRead, err := githubReader(cfg.GitHub.App)
	if err != nil {
		return err
	}
	tm := tmux.New(sessionCfg.tmuxServer)
	var repos []string
	for _, name := range cfg.RepoNames() {
		r, _ := cfg.Repo(name)
		repos = append(repos, r.Path)
	}
	runner := session.NewTmuxRunner(tm, home, hopperBin).WithCommands(sessionCfg.commands).WithRepos(repos)
	var sessions *session.Service
	var flow *workflow.Service
	critics := crit.New(func(ctx context.Context, taskID, cardID string, comments []crit.Comment) error {
		return flow.FinishReview(ctx, taskID, cardID, reviewComments(comments))
	})
	flow = workflow.New(workflow.Deps{
		Store: st,
		Send: func(ctx context.Context, id, msg string) (int, error) {
			return sessions.Send(ctx, id, msg)
		},
		StartSession: func(ctx context.Context, taskID string) (*store.Session, error) {
			return sessions.StartForTask(ctx, taskID)
		},
		StartReviewer: func(ctx context.Context, taskID string) (*store.Session, error) {
			return sessions.StartReviewer(ctx, taskID)
		},
		AdoptSession: func(ctx context.Context, sessionID string) (bool, error) {
			return sessions.Adopt(ctx, sessionID)
		},
		StopSession: func(ctx context.Context, sessionID, reason string) error {
			return sessions.Stop(ctx, sessionID, reason)
		},
		StopSessions: func(ctx context.Context, taskID string) error {
			return sessions.StopTask(ctx, taskID)
		},
		ReplaceSession: func(ctx context.Context, taskID string, role store.SessionRole, reason string) (*store.Session, error) {
			return sessions.Replace(ctx, taskID, role, reason)
		},
		Linear:     lin,
		GH:         gh.CLI{},
		GHRead:     ghRead,
		HTTPPort:   portOf(httpAddr),
		DocsDir:    filepath.Join(home, "docs"),
		RunsDir:    filepath.Join(home, "runs"),
		Config:     cfg,
		ConfigPath: cfgFile,
		ListModels: harness.Models,
		CritPort:   critics.Port,
	})
	sessions = session.NewService(st, runner, flow).WithSupervision(flow, cfg.Supervisor).WithReplies(flow)

	if err := flow.BackfillDeploys(ctx); err != nil {
		slog.Warn("backfill deploys; it runs again at the next start", "err", err)
	}
	if err := flow.RecoverComments(ctx); err != nil {
		slog.Warn("recover comments being sent", "err", err)
	}
	loops := map[string]func(context.Context) error{
		"tmux runner":      runner.Run,
		"session recorder": sessions.Run,
		"run deliveries":   flow.RunDeliveries,
		"outbox":           flow.RunOutbox,
		"crit reviews":     critics.Run,
	}
	loops["task starts"] = flow.RunStarts
	loops["spare chat"] = flow.RunSpare
	loops["plans"] = flow.RunPlans
	loops["timers"] = flow.RunTimers
	loops["github watcher"] = ghwatch.New(ghwatch.Deps{Store: st, Flow: flow, GH: ghRead, Interval: cfg.GitHub.Poll}).Run
	if lin != nil {
		loops["linear ingest"] = ingest.New(ingest.Deps{Store: st, Flow: flow, Linear: lin, Interval: cfg.Linear.Poll}).Run
		loops["prod-live deploys"] = flow.RunProdDeploys
	} else {
		slog.Warn("LINEAR_API_KEY is not set: tracked parents are not read and tickets are not moved")
	}
	if httpAddr != "" {
		serveHTTP, err := listenHTTP(st, flow, tm, critics, httpAddr, httpCfg)
		if err != nil {
			return err
		}
		loops["http api"] = serveHTTP
	}

	ctx, cancel := context.WithCancel(ctx)
	var running sync.WaitGroup
	defer func() {
		cancel()
		running.Wait()
	}()
	for name, run := range loops {
		running.Go(func() {
			if err := run(ctx); err != nil {
				slog.Error("daemon loop stopped", "loop", name, "err", err)
				cancel()
			}
		})
	}

	sock := filepath.Join(home, "hopper.sock")
	slog.Info("daemon started", "version", version, "pid", os.Getpid(), "db", dbPath, "socket", sock, "tmux_socket", sessionCfg.tmuxServer, "tmux_socket_path", tm.SocketPath(),
		"repos", cfg.RepoNames(), "concurrency", cfg.Concurrency, "worktrees", cfg.WorktreesDir, "linear", lin != nil)
	status := api.DaemonStatus{Version: version, PID: os.Getpid(), DB: dbPath, Listen: httpAddr}
	if err := api.New(st, sessions, flow).WithStatus(status).Serve(ctx, sock); err != nil {
		return fmt.Errorf("serve api: %w", err)
	}
	slog.Info("daemon stopped")
	return nil
}

// listenHTTP binds before the daemon starts, so a bad address stops it at once.
func listenHTTP(
	st *store.Store,
	flow *workflow.Service,
	tm *tmux.Tmux,
	critics httpapi.Critic,
	addr string,
	cfg httpapi.Config,
) (func(context.Context) error, error) {
	srv, err := httpapi.New(st, flow, tm, cfg)
	if err != nil {
		return nil, err
	}
	srv.WithCrit(critics)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("listen on %s: %w", addr, err)
	}
	slog.Info("http api listening", "addr", ln.Addr().String(), "dev", cfg.Dev, "owner", cfg.Owner)
	return func(ctx context.Context) error { return srv.Serve(ctx, ln) }, nil
}

func reviewComments(comments []crit.Comment) []workflow.ReviewComment {
	out := make([]workflow.ReviewComment, 0, len(comments))
	for _, c := range comments {
		out = append(out, workflow.ReviewComment{File: c.Path, Side: c.Side, From: c.StartLine, To: c.EndLine, Quote: c.Quote, Body: c.Body})
	}
	return out
}

func init() {
	daemonCmd.Flags().String("listen", "", "Also serve the HTTP API at this host:port")
	daemonCmd.Flags().Bool("dev", false, "Serve the HTTP API on localhost without the tailnet check")
	daemonCmd.Flags().String("owner", "", "Tailnet login allowed to call the HTTP API")
	daemonCmd.Flags().Bool("check-config", false, "Check the config file this build would read, then exit")
	daemonCmd.Flags().String("config", config.DefaultPath, "Config file: repos, the concurrency cap and the rest (missing means the defaults)")
	daemonCmd.Flags().StringArray("harness", nil, "Replace a harness's command: <name>=<command> (repeatable)")
	daemonCmd.Flags().String("tmux-server", tmuxSocket, "Name of the tmux server sessions run on (tmux -L)")
	daemonCmd.Flags().String("linear-url", linear.DefaultURL, "Linear's GraphQL endpoint")
	rootCmd.AddCommand(daemonCmd)
}

// portOf is the port of a host:port address, or 0.
func portOf(addr string) int {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(port)
	return n
}

// laptopBuildPath is where deploy/install.sh puts the darwin/arm64 build of
// the commit it installs, for hopper up to update itself from.
func laptopBuildPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "share", "hopper", "hopper-darwin-arm64")
}
