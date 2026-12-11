package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/workflow"
)

var taskCmd = &cobra.Command{
	Use:   "task",
	Short: "Create and list tasks",
}

var taskNewCmd = &cobra.Command{
	Use:   "new",
	Short: "Create a task",
	Long: `Create a task.

With --repo, the task is queued for that repo in the daemon's config; --ticket
and --branch need it. The daemon makes a worktree at
<worktrees_dir>/<repo>/<ticket> on --branch (default: made from the ticket and
title) off origin/HEAD, and starts a session there when fewer tasks than the
concurrency cap are in coding or review.

Otherwise the task works in --dir, which must exist, and its session starts now.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		title, _ := cmd.Flags().GetString("title")
		ticket, _ := cmd.Flags().GetString("ticket")
		repo, _ := cmd.Flags().GetString("repo")
		branch, _ := cmd.Flags().GetString("branch")
		inRepo := ticket != "" || repo != "" || branch != ""
		if inRepo && repo == "" {
			return errors.New("--repo is required with --ticket or --branch: name the repo the task works in")
		}
		if inRepo && cmd.Flags().Changed("dir") {
			return errors.New("--dir is for a task in a directory; a task with --repo, --ticket or --branch gets a worktree")
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		if inRepo {
			var queued api.TaskQueued
			params := map[string]string{"title": title, "ticket": ticket, "repo": repo, "branch": branch}
			if err := c.Call(cmd.Context(), "task.new", params, &queued); err != nil {
				return err
			}
			t := queued.Task
			fmt.Printf("Queued %s: %s\n", t.ID, t.Title)
			fmt.Printf("The daemon makes its worktree in repo %s and starts a session when the cap allows.\n", t.Repo)
			fmt.Println("Follow it:  hopper task ls")
			return nil
		}
		dir, _ := cmd.Flags().GetString("dir")
		absDir, err := filepath.Abs(dir)
		if err != nil {
			return fmt.Errorf("resolve %s: %w", dir, err)
		}
		var created api.TaskCreated
		params := map[string]string{"title": title, "dir": absDir}
		if err := c.Call(cmd.Context(), "task.create", params, &created); err != nil {
			return err
		}
		fmt.Printf("Created %s: %s\n", created.Task.ID, created.Task.Title)
		fmt.Printf("Session %s is starting Claude Code in %s\n", created.Session.ID, created.Task.Worktree)
		fmt.Printf("Watch it:  tmux -L %s attach -t %s\n", tmuxSocket, created.Session.TmuxName)
		fmt.Printf("Message it: hopper send %s \"<text>\"\n", created.Session.ID)
		return nil
	},
}

var taskLsCmd = &cobra.Command{
	Use:     "ls",
	Aliases: []string{"list"},
	Short:   "List open tasks",
	Args:    cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		all, _ := cmd.Flags().GetBool("all")
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var tasks []workflow.TaskView
		if err := c.Call(cmd.Context(), "task.list", map[string]bool{"all": all}, &tasks); err != nil {
			return err
		}
		if len(tasks) == 0 {
			fmt.Println("No tasks")
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tSTAGE\tAGE\tTITLE\tBRIEF\tSTATE")
		for _, t := range tasks {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s: %s\n", t.ID, t.Stage, age(t.CreatedAt), t.Title, briefMark(t), t.State, t.Reason)
		}
		return w.Flush()
	},
}

var taskCloseCmd = &cobra.Command{
	Use:   "close <task-id>",
	Short: "Close a task that has no open PR",
	Long: `Close a task by hand, as its close card does once its PR is merged.

It stops the task's sessions, cancels its open requests, removes the worktree
and local branch hopper made for it (not a --dir task's directory), and moves
its ticket to linear.close_state (default Validation) unless the ticket is
done, cancelled or already there. A task whose PR is open is refused: merge it
from its card, or close the PR on GitHub first.

A worktree with uncommitted changes or commits on no remote is refused unless
you pass --discard, which deletes that work with the worktree, or
--keep-worktree.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		keep, _ := cmd.Flags().GetBool("keep-worktree")
		discard, _ := cmd.Flags().GetBool("discard")
		noLinear, _ := cmd.Flags().GetBool("no-linear")
		c, err := daemonClient()
		if err != nil {
			return err
		}
		params := map[string]any{"id": args[0], "keep_worktree": keep, "discard": discard, "no_linear": noLinear}
		var t store.Task
		if err := c.Call(cmd.Context(), "task.close", params, &t); err != nil {
			return err
		}
		fmt.Printf("Closed %s: %s\n", t.ID, t.Title)
		return nil
	},
}

var taskPlanCmd = &cobra.Command{
	Use:   "plan <task-id>",
	Short: "Make a queued or coding task a plan",
	Long: `Make a queued or coding task a plan, in shaping.

The task's ticket becomes the plan's own: hopper tracks it as a parent, so the
tickets the plan files under it become tasks. A queued task starts as a plan,
with the plan skill. A coding task keeps its worktree and session: when its
turn ends, its agent is told to stop coding and start the plan doc from what it
has learned. --note adds what you want from the plan.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		note, _ := cmd.Flags().GetString("note")
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var t store.Task
		if err := c.Call(cmd.Context(), "task.plan", map[string]string{"task_id": args[0], "note": note}, &t); err != nil {
			return err
		}
		fmt.Printf("%s is now a plan on %s, in %s: %s\n", t.ID, t.Ticket, t.Stage, t.Title)
		return nil
	},
}

var taskSetCmd = &cobra.Command{
	Use:   "set <setting> on|off [<task-id>]",
	Short: "Turn one of a task's settings on or off",
	Long: `Turn one of a task's settings on or off. It stays that way until changed.

Settings:
  agent_review       the agent review runs before the work comes to Ben.
                     Off during the agent review stops the reviewer and sends
                     the work to Ben; on while Ben's review card is open closes
                     the card and starts the agent review.
  before_pr          Ben reviews the diff before the coder opens the PR.
  before_reviewers   Ben picks the PR's reviewers.
  before_merge       Ben merges the PR. Off, hopper merges only when GitHub
                     shows it clean, passing and approved.

A checkpoint that is off does its step at the point its card would have been
raised, and records it on the task. Without <task-id>, the task of the hopper
session it runs in.`,
	Args: cobra.RangeArgs(2, 3),
	RunE: func(cmd *cobra.Command, args []string) error {
		var on bool
		switch args[1] {
		case "on":
			on = true
		case "off":
		default:
			return fmt.Errorf("say on or off, not %q", args[1])
		}
		params := map[string]any{"setting": args[0], "on": on}
		if len(args) == 3 {
			params["id"] = args[2]
		} else {
			id, err := agentSession("task set")
			if err != nil {
				return fmt.Errorf("%w; name the task: hopper task set %s %s <task-id>", err, args[0], args[1])
			}
			params["session_id"] = id
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var s task.Settings
		if err := c.Call(cmd.Context(), "task.set", params, &s); err != nil {
			return err
		}
		for _, setting := range task.AllSettings {
			state := "off"
			if s.On(setting) {
				state = "on"
			}
			fmt.Printf("%-17s %s\n", setting, state)
		}
		return nil
	},
}

func briefMark(t workflow.TaskView) string {
	if t.BriefStale {
		return "stale"
	}
	return "ok"
}

func age(since time.Time) string {
	d := time.Since(since)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

func init() {
	taskNewCmd.Flags().String("title", "", "What the task is (required)")
	taskNewCmd.Flags().String("dir", ".", "Directory the task works in")
	taskNewCmd.Flags().String("ticket", "", "Linear ticket, such as ENG-123")
	taskNewCmd.Flags().String("repo", "", "Repo from the daemon's config (required with --ticket or --branch)")
	taskNewCmd.Flags().String("branch", "", "Branch to work on (default: made from the ticket and title, or the title and task ID)")
	_ = taskNewCmd.MarkFlagRequired("title")
	taskLsCmd.Flags().Bool("all", false, "Include closed tasks")
	taskCloseCmd.Flags().Bool("keep-worktree", false, "Leave the worktree and local branch on disk")
	taskCloseCmd.Flags().Bool("discard", false, "Remove the worktree and local branch even with unpushed work in them")
	taskCloseCmd.MarkFlagsMutuallyExclusive("keep-worktree", "discard")
	taskCloseCmd.Flags().Bool("no-linear", false, "Leave the ticket where it is in Linear")
	taskPlanCmd.Flags().String("note", "", "What you want from the plan, beside the ticket")
	taskCmd.AddCommand(taskNewCmd, taskLsCmd, taskCloseCmd, taskPlanCmd, taskSetCmd)
	rootCmd.AddCommand(taskCmd)
}
