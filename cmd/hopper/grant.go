package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/store"
)

var grantCmd = &cobra.Command{
	Use:   "grant -f <grant.yaml>",
	Short: "Ask Ben for a grant, so runs inside it execute without asking, then end your turn",
	Long: `Ask Ben for a grant: a scope of writes that runs may make without asking him
each time, for a while and up to a number of runs. The grant is a YAML file; see
the hopper skill for the format. A run executes under it only when every one of
its steps falls inside a live grant; any other run asks Ben as usual.

Limits: duration 1m to 4h; max_runs 1 to 100 (default 50); reason 300
characters; up to 10 verbs and 10 kinds, and a kubectl grant must name its
kinds. Scripts, http steps, terraform
applies, merges and anything on site pci are never granted, and there are no
read grants.

--dry-run prints the scope in plain words and raises nothing.

End your turn after raising a grant: Ben decides it on his laptop, and may
shorten it or lower its cap. His decision arrives as your next message.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		file, _ := cmd.Flags().GetString("file")
		dryRun, _ := cmd.Flags().GetBool("dry-run")
		data, err := os.ReadFile(file)
		if err != nil {
			return fmt.Errorf("read grant file: %w", err)
		}
		g, err := run.ParseGrant(data)
		if err != nil {
			return err
		}
		if err := g.Validate(); err != nil {
			return err
		}
		length, err := g.Length()
		if err != nil {
			return err
		}
		if dryRun {
			fmt.Printf("Grant: %s\nFor %s, up to %d runs.\nReason: %s\n\nDry run: nothing was raised.\n", g.Scope.Words(), length, g.Runs(), g.Reason)
			return nil
		}
		sessionID, err := agentSession("grant")
		if err != nil {
			return err
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		params := struct {
			SessionID string `json:"session_id"`
			*run.Grant
		}{sessionID, g}
		var req store.Request
		if err := c.Call(cmd.Context(), "run_grant.raise", params, &req); err != nil {
			return err
		}
		fmt.Printf("Raised run grant request %s: %s, for %s, up to %d runs. End your turn now; Ben decides grants on his laptop, and his decision arrives as your next message.\n",
			req.ID, g.Scope.Words(), length, g.Runs())
		return nil
	},
}

func init() {
	grantCmd.Flags().StringP("file", "f", "", "The grant file (YAML)")
	grantCmd.Flags().Bool("dry-run", false, "Print the scope in plain words and raise nothing")
	_ = grantCmd.MarkFlagRequired("file")
	rootCmd.AddCommand(grantCmd)
}
