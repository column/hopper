package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/task"
)

var linkCmd = &cobra.Command{
	Use:   "link <url> [--label <text>]",
	Short: "Attach a link to your task, such as a dev server, an artifact or a PR",
	Long: `Attach a link to your session's task. The page lists the task's links, and
Ben opens them from there. Add one for something Ben will want to look at:
a dev server you started, an artifact or doc you published, a PR, a
dashboard.

The URL is http or https. The label is at most 60 characters; without one
the page shows the host and path. Running it again with the same URL changes
the label. A localhost URL is the box you run on; the page shows it as
box:<port>, and opening it forwards a port on Ben's laptop to it through
hopper up, even when the server binds only 127.0.0.1. hopper's own port
cannot be linked.

'hopper link rm <url>' removes a link. The task's PR shows by itself once it
has one.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		label, _ := cmd.Flags().GetString("label")
		sessionID, err := agentSession("link")
		if err != nil {
			return err
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var l task.Link
		if err := c.Call(cmd.Context(), "link.set", map[string]any{"session_id": sessionID, "url": args[0], "label": label}, &l); err != nil {
			return err
		}
		fmt.Printf("Linked %s as %q.\n", l.URL, l.Text)
		return nil
	},
}

var linkRmCmd = &cobra.Command{
	Use:   "rm <url>",
	Short: "Remove a link from your task",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		sessionID, err := agentSession("link rm")
		if err != nil {
			return err
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		if err := c.Call(cmd.Context(), "link.remove", map[string]any{"session_id": sessionID, "url": args[0]}, nil); err != nil {
			return err
		}
		fmt.Printf("Removed %s.\n", args[0])
		return nil
	},
}

func init() {
	linkCmd.Flags().String("label", "", "What the page shows for the link, at most 60 characters")
	linkCmd.AddCommand(linkRmCmd)
	rootCmd.AddCommand(linkCmd)
}
