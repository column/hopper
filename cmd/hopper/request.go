package main

import (
	"encoding/json"
	"fmt"
	"os"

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
		params := map[string]any{"all": all, "task_id": task}
		if task == "" {
			// Inside a session, its own task's.
			params["session_id"] = os.Getenv("HOPPER_SESSION")
		}
		if err := c.Call(cmd.Context(), "request.list", params, &requests); err != nil {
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

var requestWithdrawCmd = &cobra.Command{
	Use:   "withdraw <request-id>",
	Short: "Take a card off your task: one an agent raised, or hopper's turn-end review",
	Long: "Take an open card off your task's page when it no longer says where things stand: a question, review, ready or done card an agent raised, " +
		"or the review hopper raised when a turn ended with todos open. A run is withdrawn the same way while Ben has decided none of it. " +
		"A grant, and every other card hopper raised (CI, PR comments, merge, close, errors), closes when what it asks is done. " +
		"hopper request ls --task <task> lists your task's cards.",
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		reason, _ := cmd.Flags().GetString("reason")
		sessionID, err := agentSession("request withdraw")
		if err != nil {
			return err
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var r store.Request
		if err := c.Call(cmd.Context(), "request.withdraw", map[string]any{"session_id": sessionID, "request_id": args[0], "reason": reason}, &r); err != nil {
			return err
		}
		fmt.Printf("Withdrew %s (%s).\n", r.ID, r.Type)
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
	requestLsCmd.Flags().String("task", "", "Only requests of this task (inside a session, its own task's by default)")
	requestWithdrawCmd.Flags().String("reason", "", "Why, for the daemon's log")
	requestCmd.AddCommand(requestLsCmd, requestWithdrawCmd)
	rootCmd.AddCommand(requestCmd)
}
