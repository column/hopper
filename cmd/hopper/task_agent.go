package main

import (
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/api"
)

var taskAgentCmd = &cobra.Command{
	Use:   "agent <task>",
	Short: "Switch a task's coder or reviewer to another harness or model",
	Long: `Switch a task's coder (--role main) or reviewer (--role review) to another
harness or model. The role's session is stopped and a new one starts from the
brief: the other harness cannot read the old conversation, so a switch never
resumes it. A role with no session to run, such as the reviewer outside an
agent review, takes the change the next time it starts.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		role, _ := cmd.Flags().GetString("role")
		harnessName, _ := cmd.Flags().GetString("harness")
		model, _ := cmd.Flags().GetString("model")
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var changed api.AgentsChanged
		params := map[string]string{"task_id": args[0], "role": role, "harness": harnessName, "model": model}
		if err := c.Call(cmd.Context(), "task.agent", params, &changed); err != nil {
			return err
		}
		return printAgents(changed)
	},
}

var taskRestartCmd = &cobra.Command{
	Use:   "restart <task>",
	Short: "Restart a task's sessions from the brief",
	Long: `Restart each of a task's sessions that should be running, from the brief,
on the harness and model each role has. It clears the failure counts, so a
role whose error was abandoned is supervised again.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var changed api.AgentsChanged
		if err := c.Call(cmd.Context(), "task.restart", map[string]string{"task_id": args[0]}, &changed); err != nil {
			return err
		}
		if len(changed.Started) == 0 {
			fmt.Println("No session needed starting.")
		}
		return printAgents(changed)
	},
}

func printAgents(changed api.AgentsChanged) error {
	for _, s := range changed.Started {
		fmt.Printf("Started %s (%s %s) from the brief\n", s.ID, s.Role, s.Harness)
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ROLE\tHARNESS\tMODEL\tSTATE\tSESSION\tFAILURES")
	for _, a := range changed.Agents {
		session := "-"
		if a.Session != nil {
			session = a.Session.ID
		}
		model := a.Model
		if model == "" {
			model = "-"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%d\n", a.Role, a.Harness, model, a.State, session, a.FailCount)
	}
	return w.Flush()
}

func init() {
	taskAgentCmd.Flags().String("role", "main", "Role to switch: main (the coder) or review (the reviewer)")
	taskAgentCmd.Flags().String("harness", "", "Harness to run: claude or codex (required)")
	taskAgentCmd.Flags().String("model", "", "Model to run (default: the harness's own)")
	_ = taskAgentCmd.MarkFlagRequired("harness")
	taskCmd.AddCommand(taskAgentCmd, taskRestartCmd)
}
