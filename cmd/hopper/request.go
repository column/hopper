package main

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/workflow"
)

var requestCmd = &cobra.Command{
	Use:   "request",
	Short: "Inspect requests",
}

var requestLsCmd = &cobra.Command{
	Use:     "ls",
	Aliases: []string{"list"},
	Short:   "List open requests, oldest first",
	Args:    cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		all, _ := cmd.Flags().GetBool("all")
		task, _ := cmd.Flags().GetString("task")
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var requests []workflow.RequestView
		if err := c.Call(cmd.Context(), "request.list", map[string]any{"all": all, "task_id": task}, &requests); err != nil {
			return err
		}
		if len(requests) == 0 {
			fmt.Println("No requests")
			return nil
		}
		for _, r := range requests {
			printRequest(r)
		}
		return nil
	},
}

func printRequest(r workflow.RequestView) {
	fmt.Printf("%s  %s by %s for %s, %s ago, %s\n", r.ID, r.Type, r.RaisedBy, r.TaskID, age(r.CreatedAt), r.State)
	fmt.Printf("  %s\n", r.Title)
	if r.State != store.RequestOpen {
		fmt.Printf("  answer: %s\n", r.Answer)
		return
	}
	switch r.Type {
	case store.RequestRun:
		fmt.Println("  a run is approved or denied on the laptop")
		return
	case store.RequestRunGrant:
		fmt.Println("  a grant is approved or denied on the laptop")
		return
	}
	for i, choice := range r.Choices {
		fmt.Printf("  %d. %s\n", i+1, choice)
	}
	var q struct {
		Action string `json:"action"`
	}
	if r.Type == store.RequestQuestion && json.Unmarshal(r.Payload, &q) == nil && q.Action != "" {
		fmt.Printf("  hopper answer %s <number>\n", r.ID)
		return
	}
	fmt.Printf("  hopper answer %s <number>  |  hopper answer %s --text \"...\"\n", r.ID, r.ID)
}

func init() {
	requestLsCmd.Flags().Bool("all", false, "Include answered requests")
	requestLsCmd.Flags().String("task", "", "Only requests of this task")
	requestCmd.AddCommand(requestLsCmd)
	rootCmd.AddCommand(requestCmd)
}
