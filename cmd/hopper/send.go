package main

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/api"
)

var sendCmd = &cobra.Command{
	Use:   "send <session> <text>",
	Short: "Send a message to a session and wait until it confirms it arrived",
	Args:  cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		timeout, _ := cmd.Flags().GetDuration("timeout")
		c, err := daemonClient()
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), timeout)
		defer cancel()
		start := time.Now()
		var result api.SendResult
		params := map[string]string{"session_id": args[0], "text": args[1]}
		if err := c.Call(ctx, "session.send", params, &result); err != nil {
			return err
		}
		fmt.Printf("Confirmed by %s after %d attempt(s) in %s\n", args[0], result.Attempts, time.Since(start).Round(time.Millisecond))
		return nil
	},
}

func init() {
	sendCmd.Flags().Duration("timeout", 10*time.Minute, "How long to wait, including for a running turn to end")
	rootCmd.AddCommand(sendCmd)
}
