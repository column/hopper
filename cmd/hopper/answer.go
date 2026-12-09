package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/api"
)

var answerCmd = &cobra.Command{
	Use:   `answer <request> [<option number> | --text "<reply>"]`,
	Short: "Answer a request and deliver the answer to its session",
	Long: `Answer an open request with an option number, or with --text (at most 1000
characters). A review's option 1 approves it; --text redirects. The answer is
pasted into the session that raised the request, and this returns once the
session confirms it arrived.`,
	Args: cobra.RangeArgs(1, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		text, _ := cmd.Flags().GetString("text")
		timeout, _ := cmd.Flags().GetDuration("timeout")
		params := map[string]any{"request_id": args[0]}
		switch {
		case len(args) == 2 && text != "":
			return errors.New("give an option number or --text, not both")
		case len(args) == 2:
			option, err := strconv.Atoi(args[1])
			if err != nil {
				return fmt.Errorf("option must be a number, got %q", args[1])
			}
			params["option"] = option
		case text != "":
			params["text"] = text
		default:
			return errors.New("give an option number or --text")
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), timeout)
		defer cancel()
		var result api.AnswerResult
		if err := c.Call(ctx, "request.answer", params, &result); err != nil {
			return err
		}
		if result.Request.SessionID == "" {
			fmt.Printf("Answered %s; the daemon acted on it\n", result.Request.ID)
			return nil
		}
		fmt.Printf("Answered %s; %s confirmed it after %d attempt(s)\n", result.Request.ID, result.Request.SessionID, result.Attempts)
		return nil
	},
}

func init() {
	answerCmd.Flags().String("text", "", "Answer in your own words instead of picking an option")
	answerCmd.Flags().Duration("timeout", 10*time.Minute, "How long to wait for delivery, including for a running turn to end")
	rootCmd.AddCommand(answerCmd)
}
