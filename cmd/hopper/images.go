package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/git"
	"github.com/column/hopper/internal/primages"
	"github.com/column/hopper/internal/workflow"
)

var imagesCmd = &cobra.Command{
	Use:   "images",
	Short: "List the images attached to your task",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		list, err := taskImages(cmd)
		if err != nil {
			return err
		}
		if len(list.Images) == 0 {
			fmt.Println("Your task has no images. Attach one with hopper link --file <image>.")
			return nil
		}
		for _, d := range list.Images {
			fmt.Printf("%s\t%s\n", d.ID, d.Title)
		}
		return nil
	},
}

var imagesPublishCmd = &cobra.Command{
	Use:   "publish",
	Short: "Push your task's images to origin and print the markdown that shows them in the PR",
	Long: `Push your task's images, oldest first, to refs/hopper/images/<task> on the
worktree's origin, never to a branch, and print one markdown image per line
for the PR's description. GitHub loads each image with the reader's own login.
Run it from the worktree. With no images it prints nothing.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		list, err := taskImages(cmd)
		if err != nil {
			return err
		}
		if len(list.Images) == 0 {
			fmt.Fprintln(os.Stderr, "Your task has no images.")
			return nil
		}
		dir, err := os.Getwd()
		if err != nil {
			return err
		}
		remote, err := git.Output(cmd.Context(), dir, "config", "--get", "remote.origin.url")
		if err != nil {
			return err
		}
		repo, err := primages.RepoURL(remote)
		if err != nil {
			return err
		}
		images := make([]primages.Image, 0, len(list.Images))
		for _, d := range list.Images {
			title := d.Title
			if title == "" {
				title = filepath.Base(d.Path)
			}
			images = append(images, primages.Image{Title: title, Path: d.Path})
		}
		ref := primages.Ref(list.TaskID)
		commit, names, err := primages.Publish(cmd.Context(), dir, ref, "hopper: images for "+list.TaskID, images)
		if err != nil {
			return err
		}
		fmt.Print(primages.Markdown(repo, commit, images, names))
		return nil
	},
}

func taskImages(cmd *cobra.Command) (*workflow.TaskImages, error) {
	sessionID, err := agentSession("images")
	if err != nil {
		return nil, err
	}
	c, err := daemonClient()
	if err != nil {
		return nil, err
	}
	var list workflow.TaskImages
	if err := c.Call(cmd.Context(), "image.list", map[string]any{"session_id": sessionID}, &list); err != nil {
		return nil, err
	}
	return &list, nil
}

func init() {
	imagesCmd.AddCommand(imagesPublishCmd)
	rootCmd.AddCommand(imagesCmd)
}
