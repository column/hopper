package main

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/when"
)

var waitCmd = &cobra.Command{
	Use:   "wait --until <time> --reason <why>",
	Short: "Wait for a time with nothing to do until then; hopper wakes your session with \"Wait over\"",
	Long: "For a wait that is only about time, such as checking a stack again in 10 minutes. Your task shows as waiting, " +
		"not as stopped with todos open, and you end your turn. At --until hopper sends \"Wait over: <reason>\", which starts " +
		"your next turn, or a fresh session's from the brief. Anything that starts a turn sooner, such as Ben's reply, ends the wait. " +
		"Use it instead of your harness's sleep, loop or wakeup. --until is at most 7 days away; for longer, file a ticket with hopper later.",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		at, _ := cmd.Flags().GetString("until")
		until, err := when.Parse(at, time.Now())
		if err != nil {
			return fmt.Errorf("hopper wait --until: %w", err)
		}
		reason, _ := cmd.Flags().GetString("reason")
		sessionID, err := agentSession("wait")
		if err != nil {
			return err
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var w store.Timer
		params := map[string]any{"session_id": sessionID, "until": until, "reason": reason}
		if err := c.Call(cmd.Context(), "wait.until", params, &w); err != nil {
			return err
		}
		fmt.Printf("Waiting until %s: %s\nEnd your turn now; hopper wakes this session with \"Wait over\" then, or sooner if anything else does.\n",
			w.DueAt.Local().Format("Mon 2006-01-02 15:04 MST"), w.Reason)
		return nil
	},
}

func init() {
	waitCmd.Flags().String("until", "", "When to wake: 15m, 1h, 18:10 (today), \"2026-12-12 09:00\" or RFC 3339; at most 7 days away (required)")
	waitCmd.Flags().String("reason", "", "Why you wait, which Ben sees and the wake message repeats (required)")
	_ = waitCmd.MarkFlagRequired("until")
	_ = waitCmd.MarkFlagRequired("reason")
	rootCmd.AddCommand(waitCmd)
}
