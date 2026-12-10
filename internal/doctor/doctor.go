package doctor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/gh"
	"github.com/column/hopper/internal/harness"
	"github.com/column/hopper/internal/tailscale"
)

const (
	commandTimeout = 15 * time.Second
	minFreeBytes   = 10 << 30
	unit           = "hopper"
	oauthTokenVar  = "CLAUDE_CODE_OAUTH_TOKEN"
)

var errNoDaemon = errors.New("the daemon is not reachable")

type Config struct {
	User    string
	Tag     string
	Version string
	// EnvFile is the file the unit loads into the daemon's environment.
	EnvFile string
	// DaemonConfig is the daemon's config file, for its github.app_* keys.
	DaemonConfig string
}

type Result struct {
	Name   string
	Detail string
	Err    error
	// Warning is a problem that leaves the box usable; the check passes.
	Warning string
}

// warning marks a check's error as one the box can run with.
type warning struct{ error }

type Doctor struct {
	cfg          Config
	daemonStatus func(context.Context) (api.DaemonStatus, error)
	command      func(ctx context.Context, name string, args ...string) ([]byte, error)
	// accessCommand runs the access checks' calls with the box's own AWS and
	// Kubernetes config.
	accessCommand func(ctx context.Context, name string, args ...string) ([]byte, error)
	tailnetSelf   func(context.Context) (tailscale.Self, error)
	diskSpace     func(path string) (free, total uint64, err error)
	claudeSetup   func() error
	githubApp     func(context.Context) (string, error)
}

func New(cfg Config, daemonStatus func(context.Context) (api.DaemonStatus, error)) *Doctor {
	return &Doctor{
		cfg:           cfg,
		daemonStatus:  daemonStatus,
		command:       runCommand,
		accessCommand: runAccessCommand,
		tailnetSelf:   tailscale.New().Self,
		diskSpace:     diskSpace,
		claudeSetup:   checkClaudeSetup,
		githubApp:     func(ctx context.Context) (string, error) { return checkGitHubApp(ctx, cfg.DaemonConfig) },
	}
}

type check struct {
	name string
	run  func(context.Context) (string, error)
}

func (d *Doctor) Run(ctx context.Context) []Result {
	status, err := d.daemonStatus(ctx)
	if err != nil {
		status, err = api.DaemonStatus{}, fmt.Errorf("%w: %w", errNoDaemon, err)
	}
	daemon := daemonCheck{status: status, err: err}
	checks := []check{
		{"tmux", d.checkTmux},
		{"git", d.checkGit},
		{"gh auth", d.checkGH},
		{"github app", d.githubApp},
		{"claude login", d.checkClaudeLogin},
		{"claude setup", d.checkClaudeSetup},
		{"codex login", d.checkCodexLogin},
		{"crit", d.checkCrit},
		{"tailscale", d.checkTailscale},
		{"tailnet firewall", d.checkFirewall},
		{"daemon", daemon.with(d.checkDaemon)},
		{"systemd unit", func(ctx context.Context) (string, error) { return d.checkUnit(ctx, daemon) }},
		{"lingering", d.checkLinger},
		{"agent env", d.checkEnvFile},
		{"database volume", daemon.with(d.checkDatabaseVolume)},
		{"disk space", daemon.with(d.checkDiskSpace)},
	}
	results := make([]Result, 0, len(checks))
	for _, c := range checks {
		detail, err := c.run(ctx)
		if w := (warning{}); errors.As(err, &w) {
			results = append(results, Result{Name: c.name, Detail: detail, Warning: w.Error()})
			continue
		}
		results = append(results, Result{Name: c.name, Detail: detail, Err: err})
	}
	return results
}

type daemonCheck struct {
	status api.DaemonStatus
	err    error
}

func (dc daemonCheck) with(run func(context.Context, api.DaemonStatus) (string, error)) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		if dc.err != nil {
			return "", dc.err
		}
		return run(ctx, dc.status)
	}
}

func (d *Doctor) checkTmux(ctx context.Context) (string, error) {
	out, err := d.command(ctx, "tmux", "-V")
	return firstLine(out), err
}

func (d *Doctor) checkGit(ctx context.Context) (string, error) {
	out, err := d.command(ctx, "git", "--version")
	return firstLine(out), err
}

// checkCrit finds Crit, which serves Ben's reviews on the box's loopback.
// Without it only the review view is lost, so it warns.
func (d *Doctor) checkCrit(ctx context.Context) (string, error) {
	out, err := d.command(ctx, "crit", "--version")
	if err != nil {
		return "", warning{fmt.Errorf("crit is not installed, so the review view cannot open (see deploy/devbox): %w", err)}
	}
	return firstLine(out), nil
}

func (d *Doctor) checkGH(ctx context.Context) (string, error) {
	out, err := d.command(ctx, "gh", "auth", "status")
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(string(out)) {
		if _, account, ok := strings.Cut(line, "Logged in to "); ok {
			return strings.TrimSpace(account), nil
		}
	}
	return firstLine(out), nil
}

// checkGitHubApp mints a token as the daemon would and checks that the App's
// installation reaches every configured repo. The token is never shown.
func checkGitHubApp(ctx context.Context, path string) (string, error) {
	cfg, err := config.Load(path)
	if err != nil {
		return "", err
	}
	app := cfg.GitHub.App
	if app.ID == 0 {
		return "not configured: PRs are read with the gh login, which cannot see check runs", nil
	}
	a, err := gh.LoadApp(app.ID, app.Org, app.Key)
	if err != nil {
		return "", err
	}
	var repos []string
	for _, name := range cfg.RepoNames() {
		if r, _ := cfg.Repo(name); r.GitHub != "" {
			repos = append(repos, r.GitHub)
		}
	}
	return a.Covers(ctx, repos)
}

func (d *Doctor) checkClaudeLogin(ctx context.Context) (string, error) {
	version, err := d.command(ctx, "claude", "--version")
	if err != nil {
		return "", err
	}
	out, err := d.command(ctx, "claude", "auth", "status")
	if err != nil {
		return "", err
	}
	var auth struct {
		LoggedIn   bool   `json:"loggedIn"`
		AuthMethod string `json:"authMethod"`
		Email      string `json:"email"`
	}
	if err := json.Unmarshal(out, &auth); err != nil {
		return "", fmt.Errorf("decode claude auth status: %w", err)
	}
	if !auth.LoggedIn {
		return "", errors.New("claude is not logged in (run claude and /login)")
	}
	return fmt.Sprintf("%s, %s login as %s", firstLine(version), auth.AuthMethod, auth.Email), nil
}

func (d *Doctor) checkClaudeSetup(context.Context) (string, error) {
	if err := d.claudeSetup(); err != nil {
		return "", err
	}
	return "onboarding done, bypass-permissions warning accepted", nil
}

func checkClaudeSetup() error {
	config, err := harness.ClaudeConfigPath()
	if err != nil {
		return err
	}
	settings, err := harness.ClaudeSettingsPath()
	if err != nil {
		return err
	}
	return harness.CheckClaudeSetup(config, settings)
}

func (d *Doctor) checkCodexLogin(ctx context.Context) (string, error) {
	version, err := d.command(ctx, "codex", "--version")
	if err != nil {
		return "", err
	}
	out, err := d.command(ctx, "codex", "login", "status")
	if err != nil {
		return "", err
	}
	return firstLine(version) + ", " + firstLine(out), nil
}

func (d *Doctor) checkTailscale(ctx context.Context) (string, error) {
	self, err := d.tailnetSelf(ctx)
	if err != nil {
		return "", err
	}
	if self.BackendState != "Running" {
		return "", fmt.Errorf("tailscale is %s, not Running", self.BackendState)
	}
	if !slices.Contains(self.Tags, d.cfg.Tag) {
		return "", fmt.Errorf("%s is tagged %v, not %s", self.DNSName, self.Tags, d.cfg.Tag)
	}
	return self.DNSName + ", " + d.cfg.Tag, nil
}

// checkFirewall can only see that the service loaded its rules: listing the
// rules themselves needs root.
func (d *Doctor) checkFirewall(ctx context.Context) (string, error) {
	out, err := d.command(ctx, "systemctl", "is-active", "nftables")
	if err != nil {
		return "", err
	}
	return "nftables.service " + firstLine(out), nil
}

func (d *Doctor) checkDaemon(_ context.Context, status api.DaemonStatus) (string, error) {
	if status.Version != d.cfg.Version {
		return "", fmt.Errorf("the daemon runs %s and this binary is %s (systemctl --user restart %s)", status.Version, d.cfg.Version, unit)
	}
	if status.Listen == "" {
		return "", errors.New("the daemon is not serving the HTTP API (--listen)")
	}
	return fmt.Sprintf("%s, pid %d, HTTP API on %s", status.Version, status.PID, status.Listen), nil
}

func (d *Doctor) checkUnit(ctx context.Context, daemon daemonCheck) (string, error) {
	out, err := d.command(ctx, "systemctl", "--user", "show", unit, "--property=UnitFileState,ActiveState,MainPID")
	if err != nil {
		return "", err
	}
	props := map[string]string{}
	for line := range strings.Lines(string(out)) {
		k, v, _ := strings.Cut(strings.TrimSpace(line), "=")
		props[k] = v
	}
	if props["UnitFileState"] != "enabled" {
		return "", fmt.Errorf("%s.service is %q, not enabled", unit, props["UnitFileState"])
	}
	if props["ActiveState"] != "active" {
		return "", fmt.Errorf("%s.service is %s (journalctl --user -u %s)", unit, props["ActiveState"], unit)
	}
	pid := props["MainPID"]
	if daemon.err == nil && pid != strconv.Itoa(daemon.status.PID) {
		return "", fmt.Errorf("the daemon on the socket is pid %d, not the unit's pid %s: another daemon holds the home", daemon.status.PID, pid)
	}
	return fmt.Sprintf("%s.service enabled and active, pid %s", unit, pid), nil
}

func (d *Doctor) checkLinger(ctx context.Context) (string, error) {
	out, err := d.command(ctx, "loginctl", "show-user", d.cfg.User, "--property=Linger", "--value")
	if err != nil {
		return "", err
	}
	if firstLine(out) != "yes" {
		return "", fmt.Errorf("lingering is off for %s, so the daemon stops at logout (sudo loginctl enable-linger %s)", d.cfg.User, d.cfg.User)
	}
	return "on for " + d.cfg.User, nil
}

// checkEnvFile keeps CLAUDE_CODE_OAUTH_TOKEN out of the env file. Interactive
// shells on the box source it too, and a claude run with the token loses the
// claude.ai login's connectors.
func (d *Doctor) checkEnvFile(context.Context) (string, error) {
	data, err := os.ReadFile(d.cfg.EnvFile)
	if errors.Is(err, os.ErrNotExist) {
		return "no " + d.cfg.EnvFile, nil
	}
	if err != nil {
		return "", fmt.Errorf("read env file: %w", err)
	}
	var names []string
	for line := range strings.Lines(string(data)) {
		line = strings.TrimPrefix(strings.TrimSpace(line), "export ")
		name, _, ok := strings.Cut(line, "=")
		if !ok || strings.HasPrefix(name, "#") {
			continue
		}
		if name == oauthTokenVar {
			return "", fmt.Errorf("%s sets %s; remove it so claude on the box uses its claude.ai login", d.cfg.EnvFile, oauthTokenVar)
		}
		names = append(names, name)
	}
	return fmt.Sprintf("%s sets %s", d.cfg.EnvFile, strings.Join(names, ", ")), nil
}

// checkDatabaseVolume wants the database off the root disk: the home volume is
// the one that outlives the instance and is snapshotted.
func (d *Doctor) checkDatabaseVolume(ctx context.Context, status api.DaemonStatus) (string, error) {
	out, err := d.command(ctx, "findmnt", "--noheadings", "--output", "TARGET,SOURCE", "--target", status.DB)
	if err != nil {
		return "", err
	}
	fields := strings.Fields(firstLine(out))
	if len(fields) != 2 {
		return "", fmt.Errorf("findmnt: unexpected output %q", firstLine(out))
	}
	target, source := fields[0], fields[1]
	if target == "/" {
		return "", fmt.Errorf("%s is on the root disk (%s), which is lost with the instance", status.DB, source)
	}
	return fmt.Sprintf("%s on %s mounted at %s", status.DB, source, target), nil
}

func (d *Doctor) checkDiskSpace(_ context.Context, status api.DaemonStatus) (string, error) {
	dir := filepath.Dir(status.DB)
	free, total, err := d.diskSpace(dir)
	if err != nil {
		return "", err
	}
	detail := fmt.Sprintf("%s free of %s on %s", gib(free), gib(total), dir)
	if free < minFreeBytes {
		return "", fmt.Errorf("only %s, under %s", detail, gib(minFreeBytes))
	}
	return detail, nil
}

func gib(n uint64) string {
	return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
}

func firstLine(out []byte) string {
	line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	return strings.TrimSpace(line)
}

func runCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = "/"
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		what := strings.Join(append([]string{name}, args...), " ")
		if output := strings.TrimSpace(out.String()); output != "" {
			return out.Bytes(), fmt.Errorf("%s: %s: %w", what, output, err)
		}
		return out.Bytes(), fmt.Errorf("%s: %w", what, err)
	}
	return out.Bytes(), nil
}

func diskSpace(path string) (free, total uint64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, fmt.Errorf("statfs %s: %w", path, err)
	}
	size := uint64(st.Bsize)
	return st.Bavail * size, st.Blocks * size, nil
}
