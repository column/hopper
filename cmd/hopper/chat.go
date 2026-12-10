package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/store"
)

var chatCmd = &cobra.Command{
	Use:   "chat",
	Short: "Start, name, promote and close chats",
}

var chatNewCmd = &cobra.Command{
	Use:   "new",
	Short: "Start a chat in a detached worktree at origin/HEAD",
	Long: `Start a chat in a detached worktree at origin/HEAD.

The chat is in --repo, or the config's default_repo. When the config's spare
repo has a spare chat ready, it is the new chat and another spare starts.
Otherwise the daemon makes the worktree and starts the session first.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		repo, _ := cmd.Flags().GetString("repo")
		c, err := daemonClient()
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), api.ChatStartTimeout)
		defer cancel()
		var t store.Task
		if err := c.Call(ctx, "chat.new", map[string]string{"repo": repo}, &t); err != nil {
			return err
		}
		fmt.Printf("Chat %s in %s (repo %s)\n", t.ID, t.Worktree, t.Repo)
		return nil
	},
}

var chatTitleCmd = &cobra.Command{
	Use:   "title <title>",
	Short: "Name this chat (run by the chat's agent)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		sessionID, err := agentSession("chat title")
		if err != nil {
			return err
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var t store.Task
		if err := c.Call(cmd.Context(), "chat.title", map[string]string{"session_id": sessionID, "title": args[0]}, &t); err != nil {
			return err
		}
		fmt.Printf("Chat %s is now %q\n", t.ID, t.Title)
		return nil
	},
}

var chatCloseCmd = &cobra.Command{
	Use:   "close <id>",
	Short: "Close a chat: stop its session and remove its worktree",
	Long: `Close a chat: stop its session and remove its worktree.

A worktree with uncommitted changes or commits on no remote is refused unless
you pass --discard, which deletes that work with the worktree, or
--keep-worktree, which leaves the worktree on disk.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		keep, _ := cmd.Flags().GetBool("keep-worktree")
		discard, _ := cmd.Flags().GetBool("discard")
		c, err := daemonClient()
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), api.ChatCloseTimeout)
		defer cancel()
		var t store.Task
		if err := c.Call(ctx, "chat.close", map[string]any{"id": args[0], "keep_worktree": keep, "discard": discard}, &t); err != nil {
			return err
		}
		fmt.Printf("Closed chat %s\n", t.ID)
		return nil
	},
}

var chatPromoteCmd = &cobra.Command{
	Use:   "promote",
	Short: "Make this chat a Linear ticket and carry on as its task (run by the chat's agent)",
	Long: `Make this chat a Linear ticket and carry on as its task.

The daemon files an issue In Progress under --parent (a ticket) or --project (a
tracked project's title, or a project URL or slug ID), assigned to the Linear
key's user. It checks out a branch for the ticket in this worktree, keeping what
the chat changed, and the chat becomes a task in coding. --repo, if given, must
be the chat's repo.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		title, _ := cmd.Flags().GetString("title")
		parent, _ := cmd.Flags().GetString("parent")
		project, _ := cmd.Flags().GetString("project")
		repo, _ := cmd.Flags().GetString("repo")
		if (parent == "") == (project == "") {
			return errors.New("give --parent or --project, not both")
		}
		sessionID, err := agentSession("chat promote")
		if err != nil {
			return err
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		params := map[string]string{"session_id": sessionID, "title": title, "parent": parent, "project": project, "repo": repo}
		ctx, cancel := context.WithTimeout(cmd.Context(), api.PromoteTimeout)
		defer cancel()
		var t store.Task
		if err := c.Call(ctx, "task.promote", params, &t); err != nil {
			return err
		}
		fmt.Printf("This chat is now %s: %s\n", t.Ticket, t.Title)
		fmt.Printf("Branch %s is checked out here. Carry on with the code skill.\n", t.Branch)
		return nil
	},
}

func init() {
	chatNewCmd.Flags().String("repo", "", "Repo from the daemon's config (default: its default_repo)")
	chatPromoteCmd.Flags().String("title", "", "The ticket's title (required)")
	chatPromoteCmd.Flags().String("parent", "", "Parent ticket, such as ENG-123")
	chatPromoteCmd.Flags().String("project", "", "Project: a tracked one's title, or a URL or slug ID")
	chatPromoteCmd.Flags().String("repo", "", "The chat's repo (optional)")
	_ = chatPromoteCmd.MarkFlagRequired("title")
	chatCloseCmd.Flags().Bool("keep-worktree", false, "Leave the worktree on disk")
	chatCloseCmd.Flags().Bool("discard", false, "Remove the worktree even with unpushed work in it")
	chatCloseCmd.MarkFlagsMutuallyExclusive("keep-worktree", "discard")
	chatCmd.AddCommand(chatNewCmd, chatTitleCmd, chatCloseCmd, chatPromoteCmd)
	rootCmd.AddCommand(chatCmd)
}
