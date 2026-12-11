package main

import (
	"cmp"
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
repo:<name> label, else its parent's repo (hopper parent repo), else the
config's default_repo. A ticket blocked by an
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
		repo, _ := cmd.Flags().GetString("repo")
		var p store.Parent
		if err := c.Call(cmd.Context(), "parent.track", map[string]string{"ref": args[0], "repo": repo}, &p); err != nil {
			return err
		}
		note := ""
		if p.Repo != "" {
			note = repoNote(p)
		}
		fmt.Printf("Tracking %s (%s): %s%s\n", parentName(p), p.ID, p.Title, note)
		return nil
	},
}

var parentRepoCmd = &cobra.Command{
	Use:   "repo <id|ticket|title> [<repo>]",
	Short: "Set the repo a tracked parent's tickets run in; with no repo, they go back to default_repo",
	Long: `Set the repo a tracked parent's tickets run in, unless a ticket has its own
repo:<name> label. With no repo, its tickets run in the config's default_repo.
Its queued tasks move at the next ingest; started ones stay where they are.`,
	Args: cobra.RangeArgs(1, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		repo := ""
		if len(args) == 2 {
			repo = args[1]
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var p store.Parent
		if err := c.Call(cmd.Context(), "parent.set_repo", map[string]string{"ref": args[0], "repo": repo}, &p); err != nil {
			return err
		}
		fmt.Printf("%s (%s): %s%s\n", parentName(p), p.ID, p.Title, repoNote(p))
		return nil
	},
}

func repoNote(p store.Parent) string {
	if p.Repo == "" {
		return "; its tickets run in default_repo unless labelled"
	}
	return "; its tickets run in " + p.Repo + " unless labelled"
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
		fmt.Fprintln(w, "ID\tKIND\tPARENT\tREPO\tOPEN TASKS\tTRACKED\tTITLE")
		for _, p := range parents {
			repo := cmp.Or(p.Repo, "-")
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\t%s\t%s\n", p.ID, p.Kind, parentName(p.Parent), repo, p.OpenTasks, p.TrackedAt.Local().Format("2006-01-02 15:04"), p.Title)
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
	parentTrackCmd.Flags().String("repo", "", "The repo its tickets run in unless labelled (default: default_repo)")
	parentCmd.AddCommand(parentTrackCmd, parentCreateCmd, parentUntrackCmd, parentListCmd, parentRepoCmd)
	rootCmd.AddCommand(parentCmd)
}
