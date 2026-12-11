package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/plan"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/workflow"
)

var planCmd = &cobra.Command{
	Use:   "plan",
	Short: "Start a plan, or file a plan's tickets so hopper works them in order",
}

var planNewCmd = &cobra.Command{
	Use:   `new <title> --under <parent|project> (--prompt "..." | --prompt-file <file>) [--repo <repo>]`,
	Short: "Start a plan: its ticket is filed and tracked, and its agent shapes the work with you",
	Long: `Start a plan, a task that moves through shaping, slicing, filing,
implementing and done.

Its own ticket is filed in Backlog under --under (a tracked parent issue or
project, by its ticket, title or ID) and tracked as a parent, so the tickets
the plan files under it become tasks. Its agent runs the plan skill with your
prompt, in a worktree of --repo or, with none, a scratch directory. Each gate
is a card you approve: the plan doc moves it to slicing, the tickets to
filing, which files them and moves it to implementing. It is done once every
ticket has landed or been dropped.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		under, _ := cmd.Flags().GetString("under")
		repo, _ := cmd.Flags().GetString("repo")
		prompt, _ := cmd.Flags().GetString("prompt")
		promptFile, _ := cmd.Flags().GetString("prompt-file")
		if (prompt == "") == (promptFile == "") {
			return errors.New("give the prompt with --prompt or --prompt-file, one of them")
		}
		if promptFile != "" {
			data, err := readFileOrStdin(promptFile)
			if err != nil {
				return fmt.Errorf("read the prompt: %w", err)
			}
			prompt = string(data)
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var t store.Task
		params := map[string]string{"title": args[0], "prompt": prompt, "under": under, "repo": repo}
		if err := c.Call(cmd.Context(), "plan.create", params, &t); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Started plan %s on %s: %s\n", t.ID, t.Ticket, t.Title)
		return nil
	},
}

var planFileCmd = &cobra.Command{
	Use:   "file -f <tickets.yaml>",
	Short: "File a plan's tickets under a tracked parent, blockers recorded before any reaches Todo",
	Long: `File a plan's tickets under a tracked parent issue.

Every new ticket is filed in Backlog with its repo's label. Then the blocking
relations are added, every ticket is read back from Linear and checked (its
repo label and its complete set of blockers), and only then do the tickets
move to Todo, blockers first, where hopper makes tasks of them and starts each
once its blockers land.

If filing stops before the check passes, no ticket has moved to Todo. If it
stops while moving them, the ones it moved are in Todo, already checked, and
the error lists where each ticket is. Fix the cause and file the same file
again: each ticket's description ends with the line "hopper plan ticket:
<name>/<id>", so filing finds the tickets this plan made, in any state, files
only the missing ones, and leaves done or cancelled ones alone. Another plan
under the same parent, with another name, keeps its tickets apart. Add tickets to the file to grow the plan the same way.

A dry run checks the file, and with a parent named, that it exists and every
repo's label is in Linear. It does not need the parent tracked yet.

The file is YAML:

  name: widgets          # the plan's name: the same every time you file it
  parent: ENG-123        # a tracked parent issue (or pass --parent)
  repo: hopper           # a ticket's repo when it names none (else default_repo)
  tickets:
    - id: schema         # its name in the plan: letters, digits, dashes
      title: Add the widgets table
      description: |     # markdown: what it does and why
        ...
      context: |         # optional: background, decisions by D-n
      acceptance_criteria:
        - The migration applies and rolls back
      approach: |        # optional: how to build it
      files:             # optional: the files it expects to change
        - {path: internal/store/migrations/0042_widgets.sql, change: new table}
      api_fields:        # optional, for a ticket that changes an API response
        decision_ref: D-3
        fields: [{name: id, type: id.Widget, required: true, notes: ...}]
        not_exposed: [{field: platform_id, reason: internal}]
    - id: api
      title: Serve widgets
      repo: column       # optional, overrides the file's repo
      blocked_by: [schema, ENG-456]   # ids in this file, or tickets in Linear
      hold: true         # optional: file it, but leave it in Backlog
      acceptance_criteria: [...]`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		path, _ := cmd.Flags().GetString("file")
		parent, _ := cmd.Flags().GetString("parent")
		dryRun, _ := cmd.Flags().GetBool("dry-run")
		if path == "" {
			return errors.New("give the ticket file with -f (- reads standard input)")
		}
		f, err := readPlanFile(path)
		if err != nil {
			return err
		}
		if parent != "" {
			f.Parent = parent
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), api.PlanFileTimeout+time.Minute)
		defer cancel()
		var filed workflow.FiledPlan
		if err := c.Call(ctx, "plan.file", map[string]any{"file": f, "dry_run": dryRun}, &filed); err != nil {
			return err
		}
		return printFiledPlan(cmd.OutOrStdout(), filed)
	},
}

func readPlanFile(path string) (plan.File, error) {
	data, err := readFileOrStdin(path)
	if err != nil {
		return plan.File{}, fmt.Errorf("read the ticket file: %w", err)
	}
	return plan.Parse(data)
}

// readFileOrStdin reads path, or standard input for "-".
func readFileOrStdin(path string) ([]byte, error) {
	if path == "-" {
		return io.ReadAll(os.Stdin)
	}
	return os.ReadFile(path)
}

func printFiledPlan(out io.Writer, filed workflow.FiledPlan) error {
	if filed.DryRun {
		fmt.Fprintf(out, "The plan checks out. Filing it would file these under %s, blockers first:\n", cmp.Or(filed.Parent, "its parent"))
	} else {
		fmt.Fprintf(out, "Filed under %s:\n", filed.Parent)
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tTICKET\tSTATE\tREPO\tBLOCKED BY\tTITLE")
	for _, t := range filed.Tickets {
		ticket := t.Identifier
		if t.Reused {
			ticket += " (found)"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", t.ID, dash(ticket), dash(t.State), t.Repo, dash(strings.Join(t.BlockedBy, ", ")), t.Title)
	}
	return w.Flush()
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func init() {
	planFileCmd.Flags().StringP("file", "f", "", "The ticket file (YAML; - reads standard input)")
	planFileCmd.Flags().String("parent", "", "The tracked parent issue to file under, instead of the file's parent")
	planFileCmd.Flags().Bool("dry-run", false, "Check the plan and show what filing would do, filing nothing")
	planNewCmd.Flags().String("under", "", "The tracked parent issue or project the plan's ticket is filed under")
	planNewCmd.Flags().String("repo", "", "The repo the plan's agent works in (default: a scratch directory)")
	planNewCmd.Flags().String("prompt", "", "What the plan is for")
	planNewCmd.Flags().String("prompt-file", "", "A file holding the prompt (- reads standard input)")
	planCmd.AddCommand(planFileCmd, planNewCmd)
	rootCmd.AddCommand(planCmd)
}
