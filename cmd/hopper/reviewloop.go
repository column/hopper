package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/store"
)

// maxFeedbackFile bounds what feedback -f reads; the daemon holds the text
// itself to 8000 characters.
const maxFeedbackFile = 1 << 20

var reviewLoopCmd = &cobra.Command{
	Use:   "review-loop",
	Short: "Give or answer the agent review's verdict",
	Long: `The agent review: the reviewer gives one verdict a round, feedback or
approve; the coder answers feedback and says it is ready. End your turn after
each.`,
}

var reviewLoopFeedbackCmd = &cobra.Command{
	Use:   "feedback -f <file>",
	Short: "Reviewer: send blocking issues to the coder, then end your turn",
	Long: `Send the coder the issues that block the work, read from a file (- reads
standard input). The feedback is at most 8000 characters. It ends the round:
end your turn, and the coder's answer comes back to you for re-review.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		path, _ := cmd.Flags().GetString("file")
		body, err := readFeedback(path)
		if err != nil {
			return err
		}
		l, err := callLoop(cmd, "feedback", "loop.feedback", map[string]any{"body": body})
		if err != nil {
			return err
		}
		fmt.Printf("Sent round %d's feedback to the coder. End your turn now.\n", l.Round-1)
		return nil
	},
}

var reviewLoopApproveCmd = &cobra.Command{
	Use:   `approve "<summary>"`,
	Short: "Reviewer: approve the work for Ben, then end your turn",
	Long: `Approve the work. The summary, at most 400 characters, is what Ben reads on
the review card hopper raises for him. End your turn after approving.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		l, err := callLoop(cmd, "approve", "loop.approve", map[string]any{"summary": args[0]})
		if err != nil {
			return err
		}
		fmt.Printf("Approved round %d; Ben has the review. End your turn now.\n", l.Round-1)
		return nil
	},
}

var reviewLoopReadyCmd = &cobra.Command{
	Use:   `ready ["<what changed>"]`,
	Short: "Coder: say the reviewer's feedback is answered, then end your turn",
	Long: `Say you have answered the reviewer's feedback, with an optional note of what
changed and why you left anything, at most 1000 characters. End your turn
after it: hopper sends the work back for re-review when your turn ends.`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		note := ""
		if len(args) == 1 {
			note = args[0]
		}
		if _, err := callLoop(cmd, "ready", "loop.ready", map[string]any{"note": note}); err != nil {
			return err
		}
		fmt.Println("Noted. End your turn now; hopper sends the work back for re-review.")
		return nil
	},
}

func callLoop(
	cmd *cobra.Command,
	verb, method string,
	params map[string]any,
) (*store.Loop, error) {
	sessionID, err := agentSession("review-loop " + verb)
	if err != nil {
		return nil, err
	}
	c, err := daemonClient()
	if err != nil {
		return nil, err
	}
	params["session_id"] = sessionID
	var l store.Loop
	if err := c.Call(cmd.Context(), method, params, &l); err != nil {
		return nil, err
	}
	return &l, nil
}

func readFeedback(path string) (string, error) {
	if path == "" {
		return "", errors.New("give the feedback file with -f (- reads standard input)")
	}
	in := io.Reader(os.Stdin)
	if path != "-" {
		f, err := os.Open(path)
		if err != nil {
			return "", err
		}
		defer f.Close()
		in = f
	}
	data, err := io.ReadAll(io.LimitReader(in, maxFeedbackFile+1))
	if err != nil {
		return "", fmt.Errorf("read feedback: %w", err)
	}
	if len(data) > maxFeedbackFile {
		return "", errors.New("the feedback file is over 1 MB; feedback is at most 8000 characters")
	}
	return string(data), nil
}

func init() {
	reviewLoopFeedbackCmd.Flags().StringP("file", "f", "", "File holding the feedback, at most 8000 characters (- reads standard input)")
	reviewLoopCmd.AddCommand(reviewLoopFeedbackCmd, reviewLoopApproveCmd, reviewLoopReadyCmd)
	rootCmd.AddCommand(reviewLoopCmd)
}
