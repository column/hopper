package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/doctor"
)

var doctorCmd = &cobra.Command{
	Use:   "doctor",
	Short: "Check that the devbox can run hopper",
	Long: `Check that the devbox can run hopper: tmux, git, gh auth, the GitHub App
the daemon reads PRs through (its key file is 0600, a token mints and its
installation reaches every configured repo), both harnesses
logged in, Claude past its one-time dialogs, tailscale up with the box's tag,
the tailnet firewall loaded, the daemon reachable on its socket and running
this binary under the systemd user unit with lingering on, no Claude OAuth
token in ~/.config/hopper/env, its database on the home volume rather than the
root disk, and free disk space.

--access checks instead what agents on the box can reach, from
~/.config/hopper/access.yaml (--access-config): every AWS profile resolves to
the box's read role, every kube context lists namespaces, the reads through
internalappsproxy work, and every call on the must-fail list is denied. A
must-fail call that is not denied fails the doctor loudly.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		u, err := user.Current()
		if err != nil {
			return fmt.Errorf("find current user: %w", err)
		}
		if access, _ := cmd.Flags().GetBool("access"); access {
			path, _ := cmd.Flags().GetString("access-config")
			if path == "" {
				path = filepath.Join(u.HomeDir, ".config", "hopper", "access.yaml")
			}
			return runAccessDoctor(cmd.Context(), u.Username, path)
		}
		tag, _ := cmd.Flags().GetString("tag")
		if tag == "" {
			tag = "tag:" + u.Username + "-devbox"
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		status := func(ctx context.Context) (api.DaemonStatus, error) {
			var s api.DaemonStatus
			err := c.Call(ctx, "daemon.status", nil, &s)
			return s, err
		}
		cfg := doctor.Config{
			User:    u.Username,
			Tag:     tag,
			Version: version,
			EnvFile: filepath.Join(u.HomeDir, ".config", "hopper", "env"),
			// The unit runs the daemon with the default config.
			DaemonConfig: config.DefaultPath,
		}
		return printResults(doctor.New(cfg, status).Run(cmd.Context()))
	},
}

func runAccessDoctor(ctx context.Context, user, path string) error {
	cfg, err := doctor.LoadAccessConfig(path)
	if err != nil {
		return err
	}
	results := doctor.New(doctor.Config{User: user}, nil).Access(ctx, cfg)
	err = printResults(results)
	var allowed []string
	for _, r := range results {
		if errors.Is(r.Err, doctor.ErrNotDenied) {
			allowed = append(allowed, r.Name)
		}
	}
	if len(allowed) > 0 {
		fmt.Fprintf(os.Stderr, "\n!!! %d call(s) the box must be denied got past the policy:\n", len(allowed))
		for _, name := range allowed {
			fmt.Fprintf(os.Stderr, "!!!   %s\n", name)
		}
		fmt.Fprintln(os.Stderr, "!!! Agents on the box can do what they must not. Fix the read roles before using the box for infra work.")
	}
	return err
}

func printResults(results []doctor.Result) error {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	failed := 0
	for _, r := range results {
		if r.Err != nil {
			failed++
			fmt.Fprintf(w, "FAIL\t%s\t%v\n", r.Name, r.Err)
			continue
		}
		if r.Warning != "" {
			fmt.Fprintf(w, "warn\t%s\t%s\n", r.Name, r.Warning)
			continue
		}
		fmt.Fprintf(w, "ok\t%s\t%s\n", r.Name, r.Detail)
	}
	if err := w.Flush(); err != nil {
		return fmt.Errorf("write results: %w", err)
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d checks failed", failed, len(results))
	}
	return nil
}

func init() {
	doctorCmd.Flags().String("tag", "", "Tailnet tag the box must carry (default tag:<user>-devbox)")
	doctorCmd.Flags().Bool("access", false, "Check AWS, Kubernetes and proxy access instead, and that denied calls are denied")
	doctorCmd.Flags().String("access-config", "", "Access checks to run with --access (default ~/.config/hopper/access.yaml)")
	rootCmd.AddCommand(doctorCmd)
}
