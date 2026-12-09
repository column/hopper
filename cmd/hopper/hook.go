package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/harness"
)

const (
	hookTimeout     = 5 * time.Second
	maxPayloadBytes = 8 << 20
)

var hookCmd = &cobra.Command{
	Use:   "hook <event>",
	Short: "Report a harness hook to the daemon (run by the harness)",
	Long: `Report a harness hook to the daemon. The harness runs this with its hook
payload on stdin. Outside a hopper session (HOPPER_SESSION unset) it does nothing.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		sessionID := os.Getenv("HOPPER_SESSION")
		if sessionID == "" {
			return nil
		}
		payload, err := io.ReadAll(io.LimitReader(os.Stdin, maxPayloadBytes))
		if err != nil {
			return fmt.Errorf("read hook payload: %w", err)
		}
		if len(payload) == 0 {
			payload = []byte("{}")
		}
		if !json.Valid(payload) {
			return fmt.Errorf("hook %s: payload on stdin is not JSON", args[0])
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), hookTimeout)
		defer cancel()
		params := map[string]any{"session_id": sessionID, "event": args[0], "payload": json.RawMessage(payload)}
		var result api.HookResult
		if err := c.Call(ctx, "session.event", params, &result); err != nil {
			return err
		}
		if result.Block == "" {
			return nil
		}
		out, err := harness.ClaudeStopBlock(result.Block)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(os.Stdout, string(out))
		return err
	},
}

func init() {
	rootCmd.AddCommand(hookCmd)
}
