package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/workflow"
)

var todoCmd = &cobra.Command{
	Use:   "todo",
	Short: "Keep this session's task's todos: product-level steps, not started, in progress or done",
	Long: "A task's todos are where it stands: each one product-level step, not a fine-grained one, " +
		"that Ben reads under the goal in his queue. Add them as the work takes shape, start one when you begin it, " +
		"and mark it done when it is. Ben can add one from the page; you are told when he does.",
}

var todoAddCmd = &cobra.Command{
	Use:   "add <step>",
	Short: "Add a todo, not started (--start: in progress; --done: already finished)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		start, _ := cmd.Flags().GetBool("start")
		done, _ := cmd.Flags().GetBool("done")
		state := store.TodoNotStarted
		switch {
		case start && done:
			return fmt.Errorf("hopper todo add: give --start or --done, not both")
		case start:
			state = store.TodoInProgress
		case done:
			state = store.TodoDone
		}
		t, err := callTodo(cmd, "todo.add", map[string]any{"text": args[0], "state": state})
		if err != nil {
			return err
		}
		fmt.Printf("Added %s (%s): %s\n", t.ID, stateName(t.State), t.Text)
		return nil
	},
}

var todoStartCmd = &cobra.Command{
	Use:   "start <id>",
	Short: "Mark a todo in progress",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		t, err := callTodo(cmd, "todo.start", map[string]any{"id": args[0]})
		if err != nil {
			return err
		}
		fmt.Printf("Started %s: %s\n", t.ID, t.Text)
		return nil
	},
}

var todoDoneCmd = &cobra.Command{
	Use:   "done <id>",
	Short: "Mark a todo done, with an optional --note on what it showed",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		note, _ := cmd.Flags().GetString("note")
		t, err := callTodo(cmd, "todo.done", map[string]any{"id": args[0], "note": note})
		if err != nil {
			return err
		}
		fmt.Printf("Done %s: %s\n", t.ID, t.Text)
		return nil
	},
}

var todoDropCmd = &cobra.Command{
	Use:   "drop <id>",
	Short: "Drop a todo that no longer belongs, with --reason",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		reason, _ := cmd.Flags().GetString("reason")
		t, err := callTodo(cmd, "todo.drop", map[string]any{"id": args[0], "note": reason})
		if err != nil {
			return err
		}
		fmt.Printf("Dropped %s: %s\n", t.ID, t.Text)
		return nil
	},
}

var todoLsCmd = &cobra.Command{
	Use:   "ls",
	Short: "List this session's task's todos",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		sessionID, err := agentSession("todo ls")
		if err != nil {
			return err
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var todos []store.Todo
		if err := c.Call(cmd.Context(), "todo.list", map[string]any{"session_id": sessionID}, &todos); err != nil {
			return err
		}
		_, err = fmt.Print(todoText(todos))
		return err
	},
}

var doneCmd = &cobra.Command{
	Use:   "done",
	Short: "Say this chat's or task's work is all done: Ben closes it or says what else",
	Long: "Raise the card \"All done. Anything else?\" for this chat or task, with a --summary of what it did, then end your turn. " +
		"Every todo must be done or dropped first. Ben closes it from the card, or what he writes comes to you as his next message. " +
		"On a ticket, finished code needs only the end of your turn, which takes it on to review; done is for a task with nothing left for that flow, " +
		"such as one whose work is already on main or needed no change. After a merge that left rollout, done ends it and brings the close card. A plan moves on with hopper ready.",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		summary, _ := cmd.Flags().GetString("summary")
		sessionID, err := agentSession("done")
		if err != nil {
			return err
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var r struct {
			ID        string `json:"id"`
			RolledOut bool   `json:"rolled_out"`
		}
		if err := c.Call(cmd.Context(), "task.done", map[string]any{"session_id": sessionID, "summary": summary}, &r); err != nil {
			return err
		}
		if r.RolledOut {
			fmt.Println("Rollout done. hopper asks for the retro, then raises the close card for Ben. End your turn now.")
			return nil
		}
		fmt.Printf("Raised %s: All done. Anything else? End your turn now; Ben's answer arrives as your next message, or he closes it.\n", r.ID)
		return nil
	},
}

func callTodo(cmd *cobra.Command, method string, params map[string]any) (*store.Todo, error) {
	sessionID, err := agentSession(strings.ReplaceAll(method, ".", " "))
	if err != nil {
		return nil, err
	}
	c, err := daemonClient()
	if err != nil {
		return nil, err
	}
	params["session_id"] = sessionID
	var t store.Todo
	if err := c.Call(cmd.Context(), method, params, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

func stateName(s store.TodoState) string {
	return strings.ReplaceAll(string(s), "_", " ")
}

func todoText(todos []store.Todo) string {
	if len(todos) == 0 {
		return "No todos yet: add one with hopper todo add \"<step>\".\n"
	}
	var out strings.Builder
	for _, t := range todos {
		mark := map[store.TodoState]string{
			store.TodoNotStarted: "[ ]", store.TodoInProgress: "[~]", store.TodoDone: "[x]", store.TodoDropped: "[-]",
		}[t.State]
		fmt.Fprintf(&out, "%s %s  %s", mark, t.ID, t.Text)
		if t.By == store.TodoByBen {
			out.WriteString("  (Ben)")
		}
		if t.Note != "" {
			fmt.Fprintf(&out, "\n      %s", t.Note)
		}
		out.WriteString("\n")
	}
	return out.String()
}

func init() {
	todoAddCmd.Flags().Bool("start", false, "Add it in progress, as the step you are starting now")
	todoAddCmd.Flags().Bool("done", false, "Add it done, for a step already finished")
	todoDoneCmd.Flags().String("note", "", fmt.Sprintf("What finishing it showed, in a line (at most %d characters)", workflow.NoteLimit))
	todoDropCmd.Flags().String("reason", "", fmt.Sprintf("Why it no longer belongs (required, at most %d characters)", workflow.NoteLimit))
	todoCmd.AddCommand(todoAddCmd, todoStartCmd, todoDoneCmd, todoDropCmd, todoLsCmd)
	doneCmd.Flags().String("summary", "", "What the work did, for Ben, in a sentence or two (required, at most 400 characters)")
	rootCmd.AddCommand(todoCmd, doneCmd)
}
