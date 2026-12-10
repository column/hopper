package main

import (
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/client"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
)

var linkCmd = &cobra.Command{
	Use:   "link <url> [--label <text>] | link --file <image> [--label <text>]",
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

--file attaches an image instead, such as a before or after screenshot: a
PNG, JPEG, GIF or WebP file of at most 10 MB. hopper keeps a copy, so the
file may go once it is attached. The page shows the task's images in its
gallery, and 'hopper images publish' puts them in the PR's description.

'hopper link rm <url>' removes a link. The task's PR shows by itself once it
has one.`,
	Args: func(cmd *cobra.Command, args []string) error {
		if file, _ := cmd.Flags().GetString("file"); file != "" {
			return cobra.NoArgs(cmd, args)
		}
		return cobra.ExactArgs(1)(cmd, args)
	},
	RunE: func(cmd *cobra.Command, args []string) error {
		label, _ := cmd.Flags().GetString("label")
		file, _ := cmd.Flags().GetString("file")
		sessionID, err := agentSession("link")
		if err != nil {
			return err
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		if file != "" {
			return attachImage(cmd, c, sessionID, file, label)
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

func attachImage(cmd *cobra.Command, c *client.Client, sessionID, file, label string) error {
	path, err := filepath.Abs(file)
	if err != nil {
		return fmt.Errorf("resolve %s: %w", file, err)
	}
	var doc store.Doc
	params := map[string]any{"session_id": sessionID, "path": path, "label": label}
	if err := c.Call(cmd.Context(), "image.attach", params, &doc); err != nil {
		return err
	}
	fmt.Printf("Attached %s as %q (doc %s). The task page shows it with the task's images.\n", file, doc.Title, doc.ID)
	return nil
}

func init() {
	linkCmd.Flags().String("label", "", "What the page shows for the link, at most 60 characters")
	linkCmd.Flags().String("file", "", "Attach this image instead of a URL")
	linkCmd.AddCommand(linkRmCmd)
	rootCmd.AddCommand(linkCmd)
}
