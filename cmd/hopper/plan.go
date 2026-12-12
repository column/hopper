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
ticket has landed or been dropped.

With --auto the plan runs without you: hopper answers its gates and its
tickets' cards for you after a minute, and the tickets skip the checkpoints.
Runs, grants, a revision that changes a recorded decision, and a checkpoint
you turned on for a task still wait for you.`,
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
		auto, _ := cmd.Flags().GetBool("auto")
		params := map[string]any{"title": args[0], "prompt": prompt, "under": under, "repo": repo, "auto": auto}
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
      start_after: 2026-12-20 09:00   # optional: Backlog until then (or 3d), then Todo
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
		params := map[string]any{"file": f, "dry_run": dryRun, "session_id": os.Getenv("HOPPER_SESSION")}
		if err := c.Call(ctx, "plan.file", params, &filed); err != nil {
			return err
		}
		return printFiledPlan(cmd.OutOrStdout(), filed)
	},
}

var planSuggestCmd = &cobra.Command{
	Use:   `suggest "<what>" --why "<why>" [--kind ticket|change|design] [--ticket ENG-123]`,
	Short: "Propose a follow-up to your task's plan: a new ticket, a change to one not started, or a design correction",
	Long: `Propose a change to the plan your task is a ticket of, rather than widen
your own ticket or file one. Only the plan's agent files tickets under the
plan: your suggestion wakes it, it groups the suggestions waiting, and it
brings them to Ben on one card. Your own work goes on meanwhile.

  --kind ticket   a new ticket (the default)
  --kind change   a change to a ticket that has not started: name it with --ticket
  --kind design   a correction to the plan's design`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		why, _ := cmd.Flags().GetString("why")
		kind, _ := cmd.Flags().GetString("kind")
		ticket, _ := cmd.Flags().GetString("ticket")
		if strings.TrimSpace(why) == "" {
			return errors.New("say why with --why")
		}
		sessionID, err := agentSession("plan suggest")
		if err != nil {
			return err
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var sg store.PlanSuggestion
		params := map[string]any{"session_id": sessionID, "what": args[0], "why": why, "kind": kind, "ticket": ticket}
		if err := c.Call(cmd.Context(), "plan.suggest", params, &sg); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Suggested %s to the plan (%s). Its agent takes it to Ben; go on with your own ticket.\n", sg.Kind, sg.ID)
		return nil
	},
}

var planSuggestionsCmd = &cobra.Command{
	Use:   "suggestions",
	Short: "List the suggestions on your plan that Ben has not decided",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		sessionID, err := agentSession("plan suggestions")
		if err != nil {
			return err
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var open []store.PlanSuggestion
		if err := c.Call(cmd.Context(), "plan.suggestions", map[string]any{"session_id": sessionID}, &open); err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		if len(open) == 0 {
			fmt.Fprintln(out, "No suggestions are waiting.")
			return nil
		}
		for _, sg := range open {
			on := ""
			if sg.Ticket != "" {
				on = " to " + sg.Ticket
			}
			state := "waiting"
			if sg.RequestID != "" {
				state = "on card " + sg.RequestID
			}
			fmt.Fprintf(out, "%s  %s%s, from %s (%s)\n  What: %s\n  Why: %s\n\n", sg.ID, sg.Kind, on, cmp.Or(sg.FromTicket, sg.FromTask), state, sg.What, sg.Why)
		}
		return nil
	},
}

var planPauseCmd = &cobra.Command{
	Use:   `pause <ticket> --reason "..."`,
	Short: "Pause a ticket of a plan: it stops at the end of its turn and keeps its worktree",
	Long: `Pause a ticket of a plan. Its task stops at the end of its turn, keeps its
worktree, and is sent nothing and started by nothing until it is resumed; the
pause and its reason show on the page. From the plan's agent this asks Ben
first, on a card; run by Ben it pauses at once.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		reason, _ := cmd.Flags().GetString("reason")
		if strings.TrimSpace(reason) == "" {
			return errors.New("say why with --reason")
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var res workflow.PauseResult
		params := map[string]any{"session_id": os.Getenv("HOPPER_SESSION"), "ticket": args[0], "reason": reason}
		if err := c.Call(cmd.Context(), "plan.pause", params, &res); err != nil {
			return err
		}
		if res.RequestID != "" {
			fmt.Fprintf(cmd.OutOrStdout(), "Asked Ben to pause %s (%s). End your turn; his answer arrives as your next message.\n", res.Task.Ticket, res.RequestID)
			return nil
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Paused %s: it stops at the end of its turn.\n", res.Task.Ticket)
		return nil
	},
}

var planResumeCmd = &cobra.Command{
	Use:   `resume <ticket> [--note "..."]`,
	Short: "Resume a paused ticket of a plan; its agent reads the note and its ticket again",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		note, _ := cmd.Flags().GetString("note")
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var t store.Task
		params := map[string]any{"session_id": os.Getenv("HOPPER_SESSION"), "ticket": args[0], "reason": note}
		if err := c.Call(cmd.Context(), "plan.resume", params, &t); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Resumed %s.\n", t.Ticket)
		return nil
	},
}

var planRedirectCmd = &cobra.Command{
	Use:   `redirect <ticket> --reason "..."`,
	Short: "Record in the plan's changelog that you redirected a running ticket, and why",
	Long: `Record in the plan's changelog that you redirected a running ticket of your
plan, and why, so Ben sees it on the plan's page. Run it with the signed
comment on the ticket that tells its agent what to do instead.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		reason, _ := cmd.Flags().GetString("reason")
		sessionID, err := agentSession("plan redirect")
		if err != nil {
			return err
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var t store.Task
		if err := c.Call(cmd.Context(), "plan.redirect", map[string]any{"session_id": sessionID, "ticket": args[0], "reason": reason}, &t); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Recorded the redirect of %s in the plan's changelog.\n", t.Ticket)
		return nil
	},
}

var planRetroCmd = &cobra.Command{
	Use:   "retro --doc <doc-id>",
	Short: "Record the plan's retro, once every ticket has landed or been dropped, and move the plan to done",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		docID, _ := cmd.Flags().GetString("doc")
		if docID == "" {
			return errors.New("give the retro with --doc <doc-id>; hopper show it first")
		}
		sessionID, err := agentSession("plan retro")
		if err != nil {
			return err
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var t store.Task
		if err := c.Call(cmd.Context(), "plan.retro", map[string]any{"session_id": sessionID, "doc_id": docID}, &t); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Plan %s is done.\n", t.Ticket)
		return nil
	},
}

var planDecidedCmd = &cobra.Command{
	Use:   "decided [--plan <ticket|task-id>] [--since <duration or time>]",
	Short: "List what hopper decided for Ben on a plan: cards it answered and suggestions its planner decided",
	Long: `List, newest first, every card of a plan and of its tickets that hopper
answered for Ben, and every suggestion the plan's agent decided in auto mode:
when, on which ticket, the task's link on the page (its path after the page's
address), what was asked and what was chosen. From a plan's own
session --plan defaults to that plan. --since takes a duration back from now
(12h) or an RFC 3339 time; with none, it lists them all.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		ref, _ := cmd.Flags().GetString("plan")
		rawSince, _ := cmd.Flags().GetString("since")
		var since time.Time
		if rawSince != "" {
			var err error
			if since, err = parseSince(rawSince, time.Now()); err != nil {
				return err
			}
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var rows []workflow.Decided
		params := map[string]any{"session_id": os.Getenv("HOPPER_SESSION"), "plan": ref, "since": since}
		if err := c.Call(cmd.Context(), "plan.decided", params, &rows); err != nil {
			return err
		}
		return printDecided(cmd.OutOrStdout(), rows, time.Now())
	},
}

func printDecided(out io.Writer, rows []workflow.Decided, now time.Time) error {
	if len(rows) == 0 {
		fmt.Fprintln(out, "hopper decided nothing for Ben on this plan.")
		return nil
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "WHEN\tTICKET\tLINK\tCARD\tASKED\tCHOSE")
	for _, d := range rows {
		when := d.At.Local().Format("Jan 2 15:04")
		if now.Sub(d.At) < 24*time.Hour {
			when = d.At.Local().Format("15:04")
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", when, dash(d.Ticket), d.Link, d.Card, cutLine(d.Asked, 70), cutLine(d.Chose, 50))
	}
	return w.Flush()
}

// cutLine is s on one line, cut to at most n runes.
func cutLine(s string, n int) string {
	s = oneLine(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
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
	fmt.Fprintln(w, "ID\tTICKET\tSTATE\tREPO\tBLOCKED BY\tSTART AFTER\tLOOK\tTITLE")
	for _, t := range filed.Tickets {
		ticket := t.Identifier
		if t.Reused {
			ticket += " (found)"
		}
		look := "-"
		if t.Look {
			look = "yes"
		}
		start := "-"
		if !t.StartAt.IsZero() {
			start = t.StartAt.Local().Format("Mon 2006-01-02 15:04")
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", t.ID, dash(ticket), dash(t.State), t.Repo, dash(strings.Join(t.BlockedBy, ", ")), start, look, t.Title)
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
	planNewCmd.Flags().Bool("auto", false, "Start it in auto mode, only when Ben asked for a plan that runs without him: its gates and its tickets' cards are answered for him, except runs, grants and changed decisions")
	planSuggestCmd.Flags().String("why", "", "Why the plan should change")
	planSuggestCmd.Flags().String("kind", "ticket", "ticket, change or design")
	planSuggestCmd.Flags().String("ticket", "", "change: the ticket the change is to")
	planPauseCmd.Flags().String("reason", "", "Why it pauses; Ben sees it on the page")
	planResumeCmd.Flags().String("note", "", "What its agent should know: what changed in its ticket")
	planRetroCmd.Flags().String("doc", "", "The retro's doc ID, from hopper show")
	planRedirectCmd.Flags().String("reason", "", "What the ticket does instead, and why; Ben sees it in the plan's changelog")
	planDecidedCmd.Flags().String("plan", "", "The plan, by its ticket or task ID (default: your plan, from its agent's session)")
	planDecidedCmd.Flags().String("since", "", "Only what was decided since this long ago (12h), or since this RFC 3339 time")
	planCmd.AddCommand(planFileCmd, planNewCmd, planSuggestCmd, planSuggestionsCmd, planPauseCmd, planResumeCmd, planRedirectCmd, planRetroCmd, planDecidedCmd)
	rootCmd.AddCommand(planCmd)
}
