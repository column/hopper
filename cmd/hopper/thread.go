package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/store"
)

var threadCmd = &cobra.Command{
	Use:   "thread",
	Short: "Answer Ben's comment threads",
}

var threadReplyCmd = &cobra.Command{
	Use:   `reply <thread> "<text>"`,
	Short: "Reply in one of Ben's comment threads",
	Long: `Reply in one of Ben's comment threads, at most 2000 characters: what you
changed, or why you did not. Answer every thread he sent before ending your turn.`,
	Args: cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		sessionID, err := agentSession("thread reply")
		if err != nil {
			return err
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var reply store.Comment
		params := map[string]any{"session_id": sessionID, "thread_id": args[0], "body": args[1]}
		if err := c.Call(cmd.Context(), "thread.reply", params, &reply); err != nil {
			return err
		}
		fmt.Printf("Replied in thread %s.\n", reply.ThreadID)
		return nil
	},
}

func init() {
	threadCmd.AddCommand(threadReplyCmd)
	rootCmd.AddCommand(threadCmd)
}
