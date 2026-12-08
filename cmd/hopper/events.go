package main

import (
	"encoding/json"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/store"
)

var eventsCmd = &cobra.Command{
	Use:   "events",
	Short: "Print the daemon's event log",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		after, _ := cmd.Flags().GetInt64("after")
		limit, _ := cmd.Flags().GetInt("limit")
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var events []store.Event
		if err := c.Call(cmd.Context(), "event.list", map[string]any{"after": after, "limit": limit}, &events); err != nil {
			return err
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "SEQ\tAT\tTYPE\tTASK\tDETAIL")
		for _, e := range events {
			fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\n", e.Seq, e.At.Local().Format(time.TimeOnly), e.Type, e.TaskID, eventDetail(e))
		}
		return w.Flush()
	},
}

func eventDetail(e store.Event) string {
	var s store.Session
	if err := json.Unmarshal(e.Payload, &s); err != nil || s.Harness == "" {
		return ""
	}
	detail := fmt.Sprintf("session=%s turn=%d state=%s", s.ID, s.Turn, s.TurnState)
	if s.NativeID != "" {
		detail += " native_id=" + s.NativeID
	}
	if s.Ended() {
		detail += " ended"
	}
	return detail
}

func init() {
	eventsCmd.Flags().Int64("after", 0, "Only events after this sequence number")
	eventsCmd.Flags().Int("limit", 200, "Most events to print")
	rootCmd.AddCommand(eventsCmd)
}
