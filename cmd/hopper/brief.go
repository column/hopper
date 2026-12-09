package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/store"
)

var briefCmd = &cobra.Command{
	Use:   "brief",
	Short: "Write or read a task's brief",
}

var briefSetCmd = &cobra.Command{
	Use:   "set",
	Short: "Rewrite this session's task brief (run every turn)",
	Long: `Rewrite the whole brief of this session's task. Limits: goal 200 characters;
status 600; up to 7 --done of 120; up to 3 --next of 120; up to 7 --decided of
160. Repeat --done, --next and --decided once per item.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		flags := cmd.Flags()
		goal, _ := flags.GetString("goal")
		status, _ := flags.GetString("status")
		done, _ := flags.GetStringArray("done")
		next, _ := flags.GetStringArray("next")
		decided, _ := flags.GetStringArray("decided")
		sessionID, err := agentSession("brief set")
		if err != nil {
			return err
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		params := map[string]any{
			"session_id": sessionID, "goal": goal, "status": status,
			"done": done, "next": next, "decided": decided,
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
	fmt.Fprintf(&out, "\n\nGoal: %s\n\nStatus: %s\n", b.Goal, b.Status)
	for _, list := range []struct {
		name  string
		items []string
	}{{"Done", b.Done}, {"Next", b.Next}, {"Decided", b.Decided}} {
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

func init() {
	f := briefSetCmd.Flags()
	f.String("goal", "", "What the task is for (at most 200 characters)")
	f.String("status", "", "Where it stands now, in prose (at most 600 characters)")
	f.StringArray("done", nil, "Something finished (repeat, up to 7, at most 120 characters each)")
	f.StringArray("next", nil, "A next step, most immediate first (repeat, up to 3, at most 120 characters each)")
	f.StringArray("decided", nil, "A decision and why (repeat, up to 7, at most 160 characters each)")
	briefCmd.AddCommand(briefSetCmd, briefShowCmd)
	rootCmd.AddCommand(briefCmd)
}
