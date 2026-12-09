package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/store"
)

var reviewCmd = &cobra.Command{
	Use:   `review "<summary>"`,
	Short: "Hand work back to Ben for review, then end your turn",
	Long: `Hand work back to Ben for review. The summary is at most 400 characters and
--next, the step you propose to take next, at most 160. End your turn after
raising it: Ben's approval or reply arrives as your next message.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		next, _ := cmd.Flags().GetString("next")
		sessionID, err := agentSession("review")
		if err != nil {
			return err
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		params := map[string]any{"session_id": sessionID, "summary": args[0], "next": next}
		var req store.Request
		if err := c.Call(cmd.Context(), "request.review", params, &req); err != nil {
			return err
		}
		fmt.Printf("Raised review %s. End your turn now; Ben's answer arrives as your next message.\n", req.ID)
		return nil
	},
}

func init() {
	reviewCmd.Flags().String("next", "", "The step you propose to take next (at most 160 characters)")
	rootCmd.AddCommand(reviewCmd)
}
