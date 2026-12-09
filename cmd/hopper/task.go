package main

import (
	"fmt"
	"os"
	"path/filepath"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/workflow"
)

var taskCmd = &cobra.Command{
	Use:   "task",
	Short: "Create and list tasks",
}

var taskNewCmd = &cobra.Command{
	Use:   "new",
	Short: "Create a task",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		title, _ := cmd.Flags().GetString("title")
		dir, _ := cmd.Flags().GetString("dir")
		absDir, err := filepath.Abs(dir)
		if err != nil {
			return fmt.Errorf("resolve %s: %w", dir, err)
		}
		c, err := daemonClient()
		if err != nil {
			return err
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
	_ = taskNewCmd.MarkFlagRequired("title")
	taskLsCmd.Flags().Bool("all", false, "Include closed tasks")
	taskCmd.AddCommand(taskNewCmd, taskLsCmd)
	rootCmd.AddCommand(taskCmd)
}
