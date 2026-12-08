package main

import (
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/store"
)

var sessionCmd = &cobra.Command{
	Use:   "session",
	Short: "Inspect agent sessions",
}

var sessionLsCmd = &cobra.Command{
	Use:     "ls",
	Aliases: []string{"list"},
	Short:   "List live sessions",
	Args:    cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		all, _ := cmd.Flags().GetBool("all")
		task, _ := cmd.Flags().GetString("task")
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var sessions []store.Session
		params := map[string]any{"all": all, "task_id": task}
		if err := c.Call(cmd.Context(), "session.list", params, &sessions); err != nil {
			return err
		}
		if len(sessions) == 0 {
			fmt.Println("No sessions")
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tTASK\tROLE\tTURN\tSTATE\tAGE\tNATIVE ID")
		for _, s := range sessions {
			state := string(s.TurnState)
			if s.Ended() {
				state = "ended"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%s\t%s\t%s\n", s.ID, s.TaskID, s.Role, s.Turn, state, age(s.CreatedAt), s.NativeID)
		}
		return w.Flush()
	},
}

func init() {
	sessionLsCmd.Flags().Bool("all", false, "Include ended sessions")
	sessionLsCmd.Flags().String("task", "", "Only sessions of this task")
	sessionCmd.AddCommand(sessionLsCmd)
	rootCmd.AddCommand(sessionCmd)
}
