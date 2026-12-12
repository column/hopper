package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/workflow"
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

For work that already landed on main, coding, review and ben send a fix
forward back through approval; it lands as its own commit once approved.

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
  revision --doc <doc-id> [-f <tickets.yaml>] [--accept sg-1="why"]
           [--reject sg-2="why"] [--changes-decision D-2]: while
           implementing, the plan doc's next version and, if the revision
           files or changes tickets, the whole tickets file under the same
           name; --accept and --reject decide suggestions, each with its
           reason for the changelog, and approving it files the tickets.
           In auto mode hopper approves it itself, without a card, unless
           it names a D-n decision it changes`,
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
		verdicts, err := parseVerdicts(cmd)
		if err != nil {
			return err
		}
		if len(verdicts) > 0 {
			params["verdicts"] = verdicts
		}
		if decisions, _ := cmd.Flags().GetStringSlice("changes-decision"); len(decisions) > 0 {
			params["changes_decisions"] = decisions
		}
		if path, _ := cmd.Flags().GetString("file"); path != "" {
			data, err := readFileOrStdin(path)
			if err != nil {
				return fmt.Errorf("read the tickets file: %w", err)
			}
			params["tickets"] = string(data)
		}
		var out workflow.ReadyResult
		if err := c.Call(cmd.Context(), "task.ready", params, &out); err != nil {
			return err
		}
		if out.Decided {
			fmt.Println("Auto mode: you decided the revision, and its verdicts are in the plan's changelog. If it files tickets, hopper files them now and you'll hear when they are filed; otherwise carry out the rest of it.")
			return nil
		}
		if out.RequestID == "" {
			fmt.Printf("Ready for %s.\n", args[0])
			return nil
		}
		fmt.Printf("Ready for %s: raised %s. End your turn; Ben's answer arrives as your next message.\n", args[0], out.RequestID)
		return nil
	},
}

// parseVerdicts reads --accept and --reject flags, each "sg-1=why".
func parseVerdicts(cmd *cobra.Command) ([]workflow.SuggestionVerdict, error) {
	var verdicts []workflow.SuggestionVerdict
	for flag, verdict := range map[string]store.Verdict{"accept": store.VerdictAccepted, "reject": store.VerdictRejected} {
		raw, _ := cmd.Flags().GetStringArray(flag)
		for _, r := range raw {
			id, reason, ok := strings.Cut(r, "=")
			if !ok || strings.TrimSpace(id) == "" {
				return nil, fmt.Errorf(`--%s %q is not "sg-1=why"`, flag, r)
			}
			verdicts = append(verdicts, workflow.SuggestionVerdict{ID: strings.TrimSpace(id), Verdict: verdict, Reason: reason})
		}
	}
	return verdicts, nil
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
	readyCmd.Flags().StringArray("accept", nil, `revision: a suggestion it accepts, "sg-1=why" (repeat)`)
	readyCmd.Flags().StringArray("reject", nil, `revision: a suggestion it rejects, "sg-2=why" (repeat)`)
	readyCmd.Flags().StringSlice("changes-decision", nil, "revision: a D-n decision it changes, which Ben decides even in auto mode (D-2)")
	readyCmd.Flags().StringP("file", "f", "", "filing, revision: the tickets file (YAML; - reads standard input)")
	rootCmd.AddCommand(readyCmd)
}
