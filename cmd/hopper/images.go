package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/workflow"
)

var imagesCmd = &cobra.Command{
	Use:   "images",
	Short: "List the images attached to your task",
	Long: `List the images attached to your task, oldest first: each one's doc ID and
title. They stay in hopper and show in the task page's gallery; the pr skill
lists them in the PR's description, and Ben adds any he wants to the PR.`,
	Args: cobra.NoArgs,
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
	rootCmd.AddCommand(imagesCmd)
}
