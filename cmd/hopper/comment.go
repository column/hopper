package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/workflow"
)

var commentCmd = &cobra.Command{
	Use:   "comment <ticket> <text>",
	Short: "Post a comment on a Linear ticket for this session's task",
	Long: fmt.Sprintf(`Post a comment on a Linear ticket as the daemon, for this session's task.
The text is at most %d characters.

Use it to tell the agent working on another ticket something that changes its
work: when it is idle, hopper tells it there is a new comment on its ticket,
and it reads the comment with hopper ticket. hopper never tells you about your
own comments. Never post with a raw Linear CLI: hopper would not know the
comment is yours.`, workflow.CommentLimit),
	Args: cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		sessionID, err := agentSession("comment")
		if err != nil {
			return err
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		params := map[string]string{"session_id": sessionID, "ticket": args[0], "text": args[1]}
		var posted workflow.PostedComment
		if err := c.Call(cmd.Context(), "comment.post", params, &posted); err != nil {
			return err
		}
		fmt.Printf("Commented on %s (%s).\n", posted.Ticket, posted.LinearCommentID)
		if posted.URL != "" {
			fmt.Println(posted.URL)
		}
		return nil
	},
}

func init() {
	rootCmd.AddCommand(commentCmd)
}
