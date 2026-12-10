package main

import (
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/workflow"
)

var parentCmd = &cobra.Command{
	Use:   "parent",
	Short: "Track the Linear parents whose Todo tickets become tasks",
	Long: `Track the Linear parents whose Todo tickets become tasks.

Every linear.poll (and at once when a parent is tracked) the daemon reads each
tracked parent. A ticket under it becomes a queued task when it is in Todo, has
no sub-issues, has no human label and has no task yet. Its repo is its
repo:<name> label, else the config's default_repo. A ticket blocked by an
unresolved one waits until the blocker is done in Linear and in hopper.`,
}

var parentTrackCmd = &cobra.Command{
	Use:   "track <ticket|project>",
	Short: "Track a parent issue (ENG-123) or a project (its URL or slug ID)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var p store.Parent
		if err := c.Call(cmd.Context(), "parent.track", map[string]string{"ref": args[0]}, &p); err != nil {
			return err
		}
		fmt.Printf("Tracking %s (%s): %s\n", parentName(p), p.ID, p.Title)
		return nil
	},
}

var parentCreateCmd = &cobra.Command{
	Use:   "create <title> --project <project>",
	Short: "File a parent issue in Backlog in a project, and track it",
	Long: `File a parent issue in Backlog in a project, assigned to the key's user,
and track it. The project is a tracked one's title or ID, or any project's
URL or slug ID. Backlog keeps ingest from making the parent a task itself.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		project, _ := cmd.Flags().GetString("project")
		description, _ := cmd.Flags().GetString("description")
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var p store.Parent
		params := map[string]string{"title": args[0], "project": project, "description": description}
		if err := c.Call(cmd.Context(), "parent.create", params, &p); err != nil {
			return err
		}
		fmt.Printf("Filed and tracking %s (%s): %s\n", parentName(p), p.ID, p.Title)
		return nil
	},
}

var parentUntrackCmd = &cobra.Command{
	Use:   "untrack <id|ticket|title>",
	Short: "Stop making tasks from a parent; its tasks stay as they are",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var p store.Parent
		if err := c.Call(cmd.Context(), "parent.untrack", map[string]string{"ref": args[0]}, &p); err != nil {
			return err
		}
		fmt.Printf("Stopped tracking %s (%s); its tasks are left as they are\n", parentName(p), p.ID)
		return nil
	},
}

var parentListCmd = &cobra.Command{
	Use:     "ls",
	Aliases: []string{"list"},
	Short:   "List tracked parents",
	Args:    cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var parents []workflow.ParentView
		if err := c.Call(cmd.Context(), "parent.list", nil, &parents); err != nil {
			return err
		}
		if len(parents) == 0 {
			fmt.Println("No parents are tracked. Track one: hopper parent track ENG-123")
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tKIND\tPARENT\tOPEN TASKS\tTRACKED\tTITLE")
		for _, p := range parents {
			fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%s\t%s\n", p.ID, p.Kind, parentName(p.Parent), p.OpenTasks, p.TrackedAt.Local().Format("2006-01-02 15:04"), p.Title)
		}
		return w.Flush()
	},
}

func parentName(p store.Parent) string {
	if p.Ticket != "" {
		return p.Ticket
	}
	return "project"
}

func init() {
	parentCreateCmd.Flags().String("project", "", "The project to file it in: a tracked one's title, or a URL or slug ID")
	parentCreateCmd.Flags().String("description", "", "The issue's description, in markdown")
	parentCmd.AddCommand(parentTrackCmd, parentCreateCmd, parentUntrackCmd, parentListCmd)
	rootCmd.AddCommand(parentCmd)
}
