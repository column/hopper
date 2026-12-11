package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/request"
)

var readyCmd = &cobra.Command{
	Use:   `ready <coding|review|ben|merge|close|slicing|filing|revision> [--summary "..."] [-o "Label=>action"]...`,
	Short: "Tell hopper your task is ready for a stage, with the card Ben sees",
	Long: `Tell hopper your task is ready for a stage. Each call replaces the card
your last one raised.

  coding   back to you: cancels your open card and lifts Ben's approval
  review   starts the agent reviewer on your diff
  ben      raises Ben's card on your diff, with your summary and options
  merge    raises the card where Ben merges the open PR
  close    raises the card where Ben closes the task, once it merged or landed

ben, merge and close need --summary (at most 400 characters). Options are for
ben, at most 4, each "Label=>action": the label is what Ben clicks (at most 40
characters), the action a lowercase word. land and pr let you land on main or
open the PR on this diff; comments sends his draft comments; any other action
comes back to you as his choice. With no options Ben gets Approve and Send
comments. His choice, or his words, arrive as your next message.

A plan has stages of its own, each a card Ben approves:

  slicing  --doc <doc-id>: the plan doc (hopper show it first); approving
           moves the plan to slicing
  filing   -f <tickets.yaml>: the tickets, checked as hopper plan file
           checks them, under the plan's own ticket; approving files them
           and moves the plan to implementing
  revision --doc <doc-id> [-f <tickets.yaml>] [--answers sg-1,sg-2]:
           while implementing, the plan doc's next version and, if the
           revision files or changes tickets, the whole tickets file under
           the same name; --answers names the suggestions it decides, and
           approving it files the tickets`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		summary, _ := cmd.Flags().GetString("summary")
		raw, _ := cmd.Flags().GetStringArray("option")
		options, err := parseOptions(raw)
		if err != nil {
			return err
		}
		sessionID, err := agentSession("ready")
		if err != nil {
			return err
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		params := map[string]any{"session_id": sessionID, "stage": args[0], "summary": summary, "options": options}
		if docID, _ := cmd.Flags().GetString("doc"); docID != "" {
			params["doc_id"] = docID
		}
		if answers, _ := cmd.Flags().GetStringSlice("answers"); len(answers) > 0 {
			params["answers"] = answers
		}
		if path, _ := cmd.Flags().GetString("file"); path != "" {
			data, err := readFileOrStdin(path)
			if err != nil {
				return fmt.Errorf("read the tickets file: %w", err)
			}
			params["tickets"] = string(data)
		}
		var out struct {
			RequestID string `json:"request_id"`
		}
		if err := c.Call(cmd.Context(), "task.ready", params, &out); err != nil {
			return err
		}
		if out.RequestID == "" {
			fmt.Printf("Ready for %s.\n", args[0])
			return nil
		}
		fmt.Printf("Ready for %s: raised %s. End your turn; Ben's answer arrives as your next message.\n", args[0], out.RequestID)
		return nil
	},
}

// parseOptions reads -o "Label=>action" flags.
func parseOptions(raw []string) ([]request.Option, error) {
	options := make([]request.Option, 0, len(raw))
	for _, o := range raw {
		label, action, ok := strings.Cut(o, "=>")
		label, action = strings.TrimSpace(label), strings.TrimSpace(action)
		if !ok || label == "" || action == "" {
			return nil, fmt.Errorf(`option %q is not "Label=>action"`, o)
		}
		options = append(options, request.Option{Label: label, Action: request.OptionAction(action)})
	}
	return options, nil
}

func init() {
	readyCmd.Flags().String("summary", "", "What Ben sees on the card (at most 400 characters)")
	readyCmd.Flags().StringArrayP("option", "o", nil, `An option Ben can pick, "Label=>action" (repeat, at most 4)`)
	readyCmd.Flags().String("doc", "", "slicing, revision: the plan doc's ID, from hopper show")
	readyCmd.Flags().StringSlice("answers", nil, "revision: the suggestions it decides, from hopper plan suggestions (sg-1,sg-2)")
	readyCmd.Flags().StringP("file", "f", "", "filing, revision: the tickets file (YAML; - reads standard input)")
	rootCmd.AddCommand(readyCmd)
}
