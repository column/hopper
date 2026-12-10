package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/workflow"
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
	switch {
	case strings.HasPrefix(string(e.Type), "session."):
		return sessionDetail(e.Payload)
	case strings.HasPrefix(string(e.Type), "request."):
		var r store.Request
		if err := json.Unmarshal(e.Payload, &r); err != nil {
			return ""
		}
		return fmt.Sprintf("request=%s type=%s by=%s state=%s %s", r.ID, r.Type, r.RaisedBy, r.State, workflow.ViewRequest(r).Title)
	case strings.HasPrefix(string(e.Type), "brief."):
		var b store.Brief
		if err := json.Unmarshal(e.Payload, &b); err != nil {
			return ""
		}
		detail := fmt.Sprintf("written_in=%s/%d stale=%t", b.SessionID, b.Turn, b.Stale)
		if e.Type == store.EventBriefStopBlocked {
			detail += fmt.Sprintf(" blocked_turn=%s/%d", b.StopBlockedSession, b.StopBlockedTurn)
		}
		return detail
	case strings.HasPrefix(string(e.Type), "run."):
		var r store.Run
		if err := json.Unmarshal(e.Payload, &r); err != nil {
			return ""
		}
		return fmt.Sprintf("run=%s request=%s step=%d site=%s state=%s %s", r.ID, r.RequestID, r.Step, r.Site, r.State, run.FormatArgv(r.Argv))
	case strings.HasPrefix(string(e.Type), "wait."):
		var w store.Wait
		if err := json.Unmarshal(e.Payload, &w); err != nil {
			return ""
		}
		return fmt.Sprintf("wait=%s:%s %s", w.Kind, w.Key, w.Reason)
	case strings.HasPrefix(string(e.Type), "task."):
		var t store.Task
		if err := json.Unmarshal(e.Payload, &t); err != nil {
			return ""
		}
		detail := fmt.Sprintf("stage=%s", t.Stage)
		for _, kv := range [][2]string{{"ticket", t.Ticket}, {"parent", t.ParentID}, {"repo", t.Repo}} {
			if kv[1] != "" {
				detail += " " + kv[0] + "=" + kv[1]
			}
		}
		return detail + " " + t.Title
	case strings.HasPrefix(string(e.Type), "parent."):
		var p store.Parent
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			return ""
		}
		detail := fmt.Sprintf("parent=%s kind=%s", p.ID, p.Kind)
		if p.Ticket != "" {
			detail += " ticket=" + p.Ticket
		}
		return detail + " " + p.Title
	case strings.HasPrefix(string(e.Type), "message."):
		var m store.Message
		if err := json.Unmarshal(e.Payload, &m); err != nil {
			return ""
		}
		return fmt.Sprintf("message=%s role=%s kind=%s state=%s attempts=%d", m.ID, m.Role, m.Kind, m.State, m.Attempts)
	case strings.HasPrefix(string(e.Type), "agent."):
		var a store.Agent
		if err := json.Unmarshal(e.Payload, &a); err != nil {
			return ""
		}
		return fmt.Sprintf("role=%s harness=%s model=%s", a.Role, a.Harness, a.Model)
	}
	return ""
}

func sessionDetail(payload json.RawMessage) string {
	var s store.Session
	if err := json.Unmarshal(payload, &s); err != nil || s.Harness == "" {
		return ""
	}
	detail := fmt.Sprintf("session=%s harness=%s turn=%d state=%s", s.ID, s.Harness, s.Turn, s.TurnState)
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
