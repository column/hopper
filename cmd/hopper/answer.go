package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/task"
)

var answerCmd = &cobra.Command{
	Use:   `answer <request> [<option number>] [--text "<reply>"] [--pick <login>]... | answer <question> [--body-file <file>]`,
	Short: "Answer a request, or a question Ben asked you from the page",
	Long: `Answer an open request with an option number, or with --text (at most 1000
characters). A review's option 1 approves it; --text redirects. The answer is
pasted into the session that raised the request, and this returns once the
session confirms it arrived.

A card the daemon acts on takes what it asks for: a reviewers card option 1
with a --pick per reviewer, a close card option 1 with --text as the edited
comment or option 2 with --text as the reason.

Inside a hopper session, 'hopper answer q-...' answers a question Ben asked
you from the page. The answer is markdown, at most 20000 characters, read
from --body-file (- is standard input) or from standard input when it is not
a terminal. Ben reads it on the page.`,
	Args: cobra.RangeArgs(1, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		if strings.HasPrefix(args[0], questionPrefix) {
			return answerQuestion(cmd, args)
		}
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

const questionPrefix = "q-"

func answerQuestion(cmd *cobra.Command, args []string) error {
	if len(args) > 1 {
		return errors.New("a question takes no option number: give the answer with --body-file or on standard input")
	}
	path, _ := cmd.Flags().GetString("body-file")
	body, err := readAnswer(path, os.Stdin)
	if err != nil {
		return err
	}
	sessionID, err := agentSession("answer " + args[0])
	if err != nil {
		return err
	}
	c, err := daemonClient()
	if err != nil {
		return err
	}
	var q task.Question
	if err := c.Call(cmd.Context(), "answer.record", map[string]any{"session_id": sessionID, "question_id": args[0], "text": body}, &q); err != nil {
		return err
	}
	fmt.Printf("Answered %s; Ben reads it on the page.\n", q.ID)
	return nil
}

// readAnswer reads the answer from path, or from stdin when path is "-", or
// when path is empty and stdin is not a terminal.
func readAnswer(path string, stdin *os.File) (string, error) {
	in := io.Reader(stdin)
	switch path {
	case "-":
	case "":
		info, err := stdin.Stat()
		if err != nil || info.Mode()&os.ModeCharDevice != 0 {
			return "", errors.New("give the answer with --body-file <file>, or pipe it in")
		}
	default:
		f, err := os.Open(path)
		if err != nil {
			return "", err
		}
		defer f.Close()
		in = f
	}
	data, err := io.ReadAll(io.LimitReader(in, maxFeedbackFile+1))
	if err != nil {
		return "", fmt.Errorf("read answer: %w", err)
	}
	if len(data) > maxFeedbackFile {
		return "", errors.New("the answer is over 1 MB; an answer is at most 20000 characters")
	}
	return string(data), nil
}

func init() {
	answerCmd.Flags().String("body-file", "", "For a question: the file holding the answer in markdown (- reads standard input)")
	answerCmd.Flags().String("text", "", "Answer in your own words instead of picking an option")
	answerCmd.Flags().StringArray("pick", nil, "A reviewer to request, for a reviewers card (repeatable)")
	answerCmd.Flags().Duration("timeout", 10*time.Minute, "How long to wait for delivery, including for a running turn to end")
	rootCmd.AddCommand(answerCmd)
}
