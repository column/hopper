package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/brief"
	"github.com/column/hopper/internal/store"
)

var briefCmd = &cobra.Command{
	Use:   "brief",
	Short: "Write or read a task's brief",
}

var briefSetCmd = &cobra.Command{
	Use:   "set",
	Short: "Rewrite this session's task brief (run every turn)",
	Long: "Rewrite the whole brief of this session's task. " + brief.HowToWrite + " Limits: " + brief.Limits() +
		". Pass a multi-line value in one quoted argument. " +
		"In a chat, --title names it: a few words for what it is about, changed whenever the topic moves.",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		flags := cmd.Flags()
		if err := oldBriefFlags(cmd); err != nil {
			return err
		}
		title, _ := flags.GetString("title")
		goal, _ := flags.GetString("goal")
		status, _ := flags.GetString("status")
		sessionID, err := agentSession("brief set")
		if err != nil {
			return err
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		params := map[string]any{
			"session_id": sessionID, "title": title, "goal": goal, "status": status,
		}
		var b store.Brief
		if err := c.Call(cmd.Context(), "brief.set", params, &b); err != nil {
			return err
		}
		fmt.Printf("Brief for %s updated (turn %d)\n", b.TaskID, b.Turn)
		return nil
	},
}

var briefShowCmd = &cobra.Command{
	Use:   "show [task]",
	Short: "Print a task's brief (this session's task when none is given)",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		params := map[string]string{}
		if len(args) == 1 {
			params["task_id"] = args[0]
		} else {
			sessionID, err := agentSession("brief show without a task")
			if err != nil {
				return err
			}
			params["session_id"] = sessionID
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var b store.Brief
		if err := c.Call(cmd.Context(), "brief.get", params, &b); err != nil {
			return err
		}
		_, err = fmt.Print(briefText(&b))
		return err
	},
}

// oldBriefFlags refuses the flags the brief had before todos were their own
// records. A session started before an upgrade still has the old skill text,
// and an unknown-flag error alone does not say what to use instead.
func oldBriefFlags(cmd *cobra.Command) error {
	const todos = "todos are their own records now: `hopper todo add \"<step>\"`, `hopper todo start <id>`, `hopper todo done <id>`, and `hopper todo ls` to see them"
	for _, old := range []struct{ name, instead string }{
		{"next", "--next is gone: " + todos},
		{"decided", "--decided is gone: " + todos},
		{"todo", "--todo is gone: " + todos},
		{"done", "--done is gone: " + todos},
	} {
		if cmd.Flags().Changed(old.name) {
			return fmt.Errorf("hopper brief set: %s. The flags are --goal and an optional --status; nothing was written", old.instead)
		}
	}
	return nil
}

func briefText(b *store.Brief) string {
	var out strings.Builder
	fmt.Fprintf(&out, "Brief for %s", b.TaskID)
	if b.UpdatedAt.IsZero() {
		out.WriteString(", never written")
	} else {
		fmt.Fprintf(&out, ", written %s ago by %s in turn %d", age(b.UpdatedAt), b.SessionID, b.Turn)
	}
	if b.Stale {
		out.WriteString(" (STALE: a turn ended without rewriting it)")
	}
	fmt.Fprintf(&out, "\n\nGoal:%s\n", fieldText(b.Goal))
	if b.Status != "" {
		fmt.Fprintf(&out, "\nStatus:%s\n", fieldText(b.Status))
	}
	for _, list := range []struct {
		name  string
		items []string
	}{{"Todo", b.Todo}, {"Done", b.Done}} {
		if len(list.items) == 0 {
			continue
		}
		fmt.Fprintf(&out, "\n%s:\n", list.name)
		for _, item := range list.items {
			fmt.Fprintf(&out, "  - %s\n", item)
		}
	}
	return out.String()
}

// fieldText puts a one-line field after its label and a multi-line one
// below it.
func fieldText(s string) string {
	if strings.Contains(s, "\n") {
		return "\n" + s
	}
	return " " + s
}

func init() {
	f := briefSetCmd.Flags()
	f.String("title", "", "A chat's title: what it is about, in a few words (a task takes its title from its ticket)")
	f.String("goal", "", fmt.Sprintf("What this changes and why, in one to three sentences for a reader new to it (at most %d characters)", brief.GoalLimit))
	f.String("status", "", fmt.Sprintf("Optional: a note the todos don't carry (at most %d characters)", brief.StatusLimit))
	for _, old := range []string{"next", "decided", "todo", "done"} {
		f.StringArray(old, nil, "")
		cobra.CheckErr(f.MarkHidden(old))
	}
	briefCmd.AddCommand(briefSetCmd, briefShowCmd)
	rootCmd.AddCommand(briefCmd)
}
