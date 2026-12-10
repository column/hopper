package main

import (
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/store"
)

var showCmd = &cobra.Command{
	Use:   "show <file>",
	Short: "Put a markdown file or an image in front of Ben",
	Long: `Copy a markdown file (.md) or a PNG, JPEG, GIF or WebP image into the daemon's
docs for your task, where Ben can read it and comment on its lines. A file is at
most 10 MB, and a task shows at most 50. The copy does not change when the file
does: show it again after editing it.

To ask Ben to review it, list it on your review:
  hopper review "<summary>" --doc <doc id>`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		title, _ := cmd.Flags().GetString("title")
		sessionID, err := agentSession("show")
		if err != nil {
			return err
		}
		path, err := filepath.Abs(args[0])
		if err != nil {
			return fmt.Errorf("resolve %s: %w", args[0], err)
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var doc store.Doc
		params := map[string]any{"session_id": sessionID, "path": path, "title": title}
		if err := c.Call(cmd.Context(), "doc.show", params, &doc); err != nil {
			return err
		}
		fmt.Printf("Showed %s as doc %s (%s). Ask Ben to review it: hopper review \"<summary>\" --doc %s\n", args[0], doc.ID, doc.Kind, doc.ID)
		return nil
	},
}

func init() {
	showCmd.Flags().String("title", "", "What Ben sees it as (default: the file name; at most 120 characters)")
	rootCmd.AddCommand(showCmd)
}
