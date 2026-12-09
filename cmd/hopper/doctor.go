package main

import (
	"context"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/doctor"
)

var doctorCmd = &cobra.Command{
	Use:   "doctor",
	Short: "Check that the devbox can run hopper",
	Long: `Check that the devbox can run hopper: tmux, git, gh auth, both harnesses
logged in, Claude past its one-time dialogs, tailscale up with the box's tag,
the tailnet firewall loaded, the daemon reachable on its socket and running
this binary under the systemd user unit with lingering on, no Claude OAuth
token in ~/.config/hopper/env, its database on the home volume rather than the
root disk, and free disk space.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		u, err := user.Current()
		if err != nil {
			return fmt.Errorf("find current user: %w", err)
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
		}
		results := doctor.New(cfg, status).Run(cmd.Context())

		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		failed := 0
		for _, r := range results {
			if r.Err != nil {
				failed++
				fmt.Fprintf(w, "FAIL\t%s\t%v\n", r.Name, r.Err)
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
	},
}

func init() {
	doctorCmd.Flags().String("tag", "", "Tailnet tag the box must carry (default tag:<user>-devbox)")
	rootCmd.AddCommand(doctorCmd)
}
