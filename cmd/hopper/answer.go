package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/api"
)

var answerCmd = &cobra.Command{
	Use:   `answer <request> [<option number>] [--text "<reply>"] [--pick <login>]...`,
	Short: "Answer a request",
	Long: `Answer an open request with an option number, or with --text (at most 1000
characters). A review's option 1 approves it; --text redirects. The answer is
pasted into the session that raised the request, and this returns once the
session confirms it arrived.

A card the daemon acts on takes what it asks for: a reviewers card option 1
with a --pick per reviewer, a close card option 1 with --text as the edited
comment or option 2 with --text as the reason.`,
	Args: cobra.RangeArgs(1, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		text, _ := cmd.Flags().GetString("text")
		picks, _ := cmd.Flags().GetStringArray("pick")
		timeout, _ := cmd.Flags().GetDuration("timeout")
		params := map[string]any{"request_id": args[0]}
		if len(args) == 2 {
			option, err := strconv.Atoi(args[1])
			if err != nil {
				return fmt.Errorf("option must be a number, got %q", args[1])
			}
			params["option"] = option
		}
		if text != "" {
			params["text"] = text
		}
		if len(picks) > 0 {
			params["picks"] = picks
		}
		if by := os.Getenv("HOPPER_SESSION"); by != "" {
			params["by"] = by
		}
		if len(args) < 2 && text == "" {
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
		if result.Attempts == 0 {
			fmt.Printf("Answered %s; the daemon acted on it\n", result.Request.ID)
			return nil
		}
		fmt.Printf("Answered %s; %s confirmed it after %d attempt(s)\n", result.Request.ID, result.Request.SessionID, result.Attempts)
		return nil
	},
}

func init() {
	answerCmd.Flags().String("text", "", "Answer in your own words instead of picking an option")
	answerCmd.Flags().StringArray("pick", nil, "A reviewer to request, for a reviewers card (repeatable)")
	answerCmd.Flags().Duration("timeout", 10*time.Minute, "How long to wait for delivery, including for a running turn to end")
	rootCmd.AddCommand(answerCmd)
}
