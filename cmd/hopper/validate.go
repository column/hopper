package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/checks"
	"github.com/column/hopper/internal/store"
)

var validateCmd = &cobra.Command{
	Use:   "validate",
	Short: "Checks that prove this ticket works once it is deployed: add them while coding, run them when hopper sends them",
	Long: "A check is something you run against the live work: a page that loads, a log line, a metric, a command's output. " +
		"Add one with `hopper validate add` for any change Ben would notice in production. When the deploy is recorded, " +
		"hopper sends you the checks due at deploy+0 and the ticket is validating: run each, then report it with " +
		"`hopper validate pass` or `fail` and the evidence. The retro and close wait for them. A failure goes to Ben, who sends " +
		"the work back to you or accepts it. A check at a later offset (deploy+2h, deploy+7d) does not hold the close.",
}

var validateAddCmd = &cobra.Command{
	Use:   "add <what proves it>",
	Short: "Add a check, run at --at after the deploy (default deploy+0)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if strings.TrimSpace(args[0]) == "" {
			return fmt.Errorf("hopper validate add: say what proves the work, such as \"GET /health returns 200\"")
		}
		at, _ := cmd.Flags().GetString("at")
		if _, err := checks.ParseAt(at); err != nil {
			return fmt.Errorf("hopper validate add --at %w", err)
		}
		var c store.Check
		if err := callCheck(cmd, "add", "check.add", map[string]any{"what": args[0], "at": at}, &c); err != nil {
			return err
		}
		when := "after the deploy"
		switch {
		case !c.DueAt.IsZero():
			when = "at " + c.DueAt.Local().Format("Mon 2006-01-02 15:04 MST")
		case c.Offset > 0:
			when = "at " + checks.FormatAt(c.Offset)
		}
		fmt.Printf("Added %s (%s): %s\nhopper sends it to you %s.\n", c.ID, checks.FormatAt(c.Offset), c.What, when)
		return nil
	},
}

func reportCmd(verb string, passed bool) *cobra.Command {
	return &cobra.Command{
		Use:   verb + " <id> --evidence \"<what you ran and what it showed>\"",
		Short: map[bool]string{true: "Report a check passed, with its evidence", false: "Report a check failed, with its evidence: Ben gets a card"}[passed],
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			evidence, _ := cmd.Flags().GetString("evidence")
			if strings.TrimSpace(evidence) == "" {
				return fmt.Errorf("hopper validate %s: --evidence is required: what you ran and what it showed", verb)
			}
			var c store.Check
			params := map[string]any{"id": args[0], "passed": passed, "evidence": evidence}
			if err := callCheck(cmd, verb, "check.report", params, &c); err != nil {
				return err
			}
			if passed {
				fmt.Printf("Passed %s: %s\n", c.ID, c.What)
				return nil
			}
			fmt.Printf("Failed %s: %s\nBen has a card to send the work back to you or accept the failure. End your turn.\n", c.ID, c.What)
			return nil
		},
	}
}

var validateLsCmd = &cobra.Command{
	Use:   "ls",
	Short: "List this session's task's checks",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		var cs []store.Check
		if err := callCheck(cmd, "ls", "check.list", map[string]any{}, &cs); err != nil {
			return err
		}
		_, err := fmt.Print(checksText(cs, time.Now()))
		return err
	},
}

func callCheck(cmd *cobra.Command, verb, method string, params map[string]any, out any) error {
	sessionID, err := agentSession("validate " + verb)
	if err != nil {
		return err
	}
	c, err := daemonClient()
	if err != nil {
		return err
	}
	params["session_id"] = sessionID
	return c.Call(cmd.Context(), method, params, out)
}

// checksText is the checks as hopper validate ls prints them: one per line
// with its state and when it is due, and its evidence under it.
func checksText(cs []store.Check, now time.Time) string {
	if len(cs) == 0 {
		return "No checks. Add one with hopper validate add \"<what proves it>\".\n"
	}
	var b strings.Builder
	for _, c := range cs {
		due := checks.FormatAt(c.Offset)
		if !c.DueAt.IsZero() {
			format := "Mon Jan 2 15:04"
			if c.DueAt.Year() != now.Year() {
				format = "2006-01-02 15:04"
			}
			due += ", " + c.DueAt.Local().Format(format)
		}
		fmt.Fprintf(&b, "%s  %-9s  %s  (%s)\n", c.ID, strings.ReplaceAll(string(c.State), "_", " "), c.What, due)
		if c.Evidence != "" {
			fmt.Fprintf(&b, "    %s\n", strings.ReplaceAll(c.Evidence, "\n", "\n    "))
		}
	}
	return b.String()
}

func init() {
	validateAddCmd.Flags().String("at", "deploy+0", "When to run it after the deploy: deploy+0, deploy+30m, deploy+2h or deploy+7d")
	passCmd, failCmd := reportCmd("pass", true), reportCmd("fail", false)
	for _, c := range []*cobra.Command{passCmd, failCmd} {
		c.Flags().String("evidence", "", "What you ran and what it showed (required)")
	}
	validateCmd.AddCommand(validateAddCmd, passCmd, failCmd, validateLsCmd)
	rootCmd.AddCommand(validateCmd)
}
