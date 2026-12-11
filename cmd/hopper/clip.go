package main

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/task"
)

var clipCmd = &cobra.Command{
	Use:   `clip "<label>" (-f <file> | -f - | --text "<text>")`,
	Short: "Put text in your brief for Ben to copy to his laptop, such as a Slack message",
	Long: `Put text in your task's brief, under Clipboard, that Ben copies with one
click and pastes into something on his laptop: a Slack message or reply, a PR or Linear comment you
cannot post yourself, an email, a snippet for a form.

Use it only for what you cannot do through hopper. A command for Ben's laptop
or terminal is never a clip: stage it with 'hopper run'. Something you can post
yourself, post.

The label says what it is and where it goes, at most 60 characters ("Reply in
#eng-infra thread"). The text is copied exactly as written, at most 40000
characters; blank lines at its start and end go. Give it in a file (-f), on
standard input (-f -), or with --text. Running it again with the same label
replaces the text. A clip stays until you or Ben remove it: keep the
clipboard to what Ben still needs, and 'hopper clip rm "<label>"' a clip once
he has used it or it is no longer right.

  hopper clip "Slack reply to Dana" -f - <<'EOF'
  Deployed the fix to staging; ...
  EOF`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		file, _ := cmd.Flags().GetString("file")
		text, _ := cmd.Flags().GetString("text")
		if (file == "") == !cmd.Flags().Changed("text") {
			return errors.New("give the text with one of -f <file>, -f - or --text")
		}
		if file != "" {
			data, err := readFileOrStdin(file)
			if err != nil {
				return err
			}
			text = string(data)
		}
		sessionID, err := agentSession("clip")
		if err != nil {
			return err
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var clip task.Clip
		params := map[string]any{"session_id": sessionID, "label": args[0], "text": text}
		if err := c.Call(cmd.Context(), "clip.set", params, &clip); err != nil {
			return err
		}
		fmt.Printf("Clipped %q (%d characters). Ben copies it from the brief's Clipboard.\n", clip.Label, len([]rune(clip.Text)))
		return nil
	},
}

var clipRmCmd = &cobra.Command{
	Use:   `rm "<label>"`,
	Short: "Remove a clip from your brief",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		sessionID, err := agentSession("clip rm")
		if err != nil {
			return err
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		if err := c.Call(cmd.Context(), "clip.remove", map[string]any{"session_id": sessionID, "label": args[0]}, nil); err != nil {
			return err
		}
		fmt.Printf("Removed %q.\n", args[0])
		return nil
	},
}

var clipLsCmd = &cobra.Command{
	Use:   "ls",
	Short: "List the clips in your brief",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		sessionID, err := agentSession("clip ls")
		if err != nil {
			return err
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var clips []task.Clip
		if err := c.Call(cmd.Context(), "clip.list", map[string]any{"session_id": sessionID}, &clips); err != nil {
			return err
		}
		if len(clips) == 0 {
			fmt.Println("No clips.")
			return nil
		}
		for i, cl := range clips {
			if i > 0 {
				fmt.Println()
			}
			fmt.Printf("== %s\n%s\n", cl.Label, cl.Text)
		}
		return nil
	},
}

func init() {
	clipCmd.Flags().StringP("file", "f", "", "Read the text from this file, or - for standard input")
	clipCmd.Flags().String("text", "", "The text itself, for a short one")
	clipCmd.AddCommand(clipRmCmd, clipLsCmd)
	rootCmd.AddCommand(clipCmd)
}
