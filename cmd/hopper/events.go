package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	Long: `Print the daemon's event log, oldest first.

With no --after, prints the newest --limit events. With --after N, prints the
--limit events after sequence number N, so you can page forward from the start
(--after 0) or from the last SEQ a previous page printed. With --task ID, prints
only that task's events, paging the same way.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		c, err := daemonClient()
		if err != nil {
			return err
		}
		params, err := eventListParams(cmd)
		if err != nil {
			return err
		}
		var events []store.Event
		if err := c.Call(cmd.Context(), "event.list", params, &events); err != nil {
			return err
		}
		return printEvents(os.Stdout, events)
	},
}

func eventListParams(cmd *cobra.Command) (map[string]any, error) {
	flags := cmd.Flags()
	after, _ := flags.GetInt64("after")
	limit, _ := flags.GetInt("limit")
	task, _ := flags.GetString("task")
	params := map[string]any{"limit": limit}
	if flags.Changed("after") {
		params["after"] = after
	} else {
		params["newest"] = true
	}
	if flags.Changed("task") {
		if task = strings.TrimSpace(task); task == "" {
			return nil, errors.New("--task needs a task ID; leave it out to print every task's events")
		}
		params["task"] = task
	}
	return params, nil
}

func printEvents(out io.Writer, events []store.Event) error {
	layout := time.TimeOnly
	if spansDays(events) {
		layout = time.DateTime
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "SEQ\tAT\tTYPE\tTASK\tDETAIL")
	for _, e := range events {
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\n", e.Seq, e.At.Local().Format(layout), e.Type, e.TaskID, oneLine(eventDetail(e)))
	}
	return w.Flush()
}

func spansDays(events []store.Event) bool {
	if len(events) == 0 {
		return false
	}
	day := events[0].At.Local().Format(time.DateOnly)
	for _, e := range events[1:] {
		if e.At.Local().Format(time.DateOnly) != day {
			return true
		}
	}
	return false
}

func eventDetail(e store.Event) string {
	switch {
	case e.Type == store.EventProseQuestionBlocked:
		var b struct {
			SessionID string `json:"session_id"`
			Turn      int    `json:"turn"`
		}
		if err := json.Unmarshal(e.Payload, &b); err != nil {
			return ""
		}
		return fmt.Sprintf("blocked_turn=%s/%d", b.SessionID, b.Turn)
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
	case strings.HasPrefix(string(e.Type), "question."):
		var c store.QuestionChange
		if err := json.Unmarshal(e.Payload, &c); err != nil {
			return ""
		}
		detail := "question=" + c.ID
		if c.SessionID != "" {
			detail += fmt.Sprintf(" session=%s", c.SessionID)
		}
		if e.Type == store.EventQuestionReminded {
			detail += fmt.Sprintf(" turn=%d", c.Turn)
		}
		if text := []rune(oneLine(c.Text)); len(text) > questionDetailLimit {
			detail += " " + string(text[:questionDetailLimit-1]) + "…"
		} else if len(text) > 0 {
			detail += " " + string(text)
		}
		return detail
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
		for _, kv := range [][2]string{{"kind", chatKind(t.Kind)}, {"ticket", t.Ticket}, {"parent", t.ParentID}, {"repo", t.Repo}, {"branch", t.Branch}} {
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
	case e.Type == store.EventLoopUpdated || e.Type == store.EventLoopReset:
		var l store.Loop
		if err := json.Unmarshal(e.Payload, &l); err != nil {
			return ""
		}
		return fmt.Sprintf("round=%d phase=%s waiting_on=%s extended=%d", l.Round, l.Phase, l.WaitingOn, l.Extended)
	case e.Type == store.EventLoopVerdictBlocked:
		var b struct {
			SessionID string `json:"session_id"`
			Turn      int    `json:"turn"`
		}
		if err := json.Unmarshal(e.Payload, &b); err != nil {
			return ""
		}
		return fmt.Sprintf("session=%s turn=%d", b.SessionID, b.Turn)
	case e.Type == store.EventLinkSet || e.Type == store.EventLinkRemoved:
		var c store.LinkChange
		if err := json.Unmarshal(e.Payload, &c); err != nil {
			return ""
		}
		if e.Type == store.EventLinkRemoved {
			return fmt.Sprintf("url=%s session=%s", c.URL, c.SessionID)
		}
		return fmt.Sprintf("url=%s label=%q session=%s", c.URL, c.Label, c.SessionID)
	case e.Type == store.EventSettingChanged:
		var c store.SettingChange
		if err := json.Unmarshal(e.Payload, &c); err != nil {
			return ""
		}
		return fmt.Sprintf("setting=%s on=%t by=%s", c.Setting, c.On, c.By)
	case e.Type == store.EventCheckpointAuto:
		var c store.CheckpointAuto
		if err := json.Unmarshal(e.Payload, &c); err != nil {
			return ""
		}
		return fmt.Sprintf("checkpoint=%s request=%s %s", c.Checkpoint, c.RequestID, c.Did)
	case strings.HasPrefix(string(e.Type), "loop."):
		var le store.LoopEvent
		if err := json.Unmarshal(e.Payload, &le); err != nil {
			return ""
		}
		return fmt.Sprintf("round=%d type=%s session=%s chars=%d", le.Round, le.Type, le.SessionID, len([]rune(le.Body)))
	case strings.HasPrefix(string(e.Type), "note."):
		var n store.Note
		if err := json.Unmarshal(e.Payload, &n); err != nil {
			return ""
		}
		return fmt.Sprintf("note=%s source=%s external_id=%s state=%s", n.ID, n.Source, n.ExternalID, n.State)
	case e.Type == store.EventCommentPosted:
		var p store.Posted
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			return ""
		}
		return fmt.Sprintf("comment=%s ticket=%s", p.LinearCommentID, p.Ticket)
	case e.Type == store.EventDocAdded:
		var d store.Doc
		if err := json.Unmarshal(e.Payload, &d); err != nil {
			return ""
		}
		return fmt.Sprintf("doc=%s kind=%s round=%d %s", d.ID, d.Kind, d.Round, d.Title)
	case strings.HasPrefix(string(e.Type), "chat."):
		var c store.Chat
		if err := json.Unmarshal(e.Payload, &c); err != nil {
			return ""
		}
		return fmt.Sprintf("repo=%s spare=%t", c.Repo, c.Spare)
	case e.Type == store.EventPRUpdated:
		var p store.PR
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			return ""
		}
		return fmt.Sprintf("pr=%d state=%s ci=%s mergeable=%s review=%s head=%.12s %s", p.Number, p.State, p.CI, p.Mergeable, p.Review, p.HeadSHA, p.URL)
	case strings.HasPrefix(string(e.Type), "agent."):
		var a store.Agent
		if err := json.Unmarshal(e.Payload, &a); err != nil {
			return ""
		}
		detail := fmt.Sprintf("role=%s harness=%s model=%s", a.Role, a.Harness, a.Model)
		if e.Type == store.EventAgentUpdated {
			detail += fmt.Sprintf(" fail_count=%d", a.FailCount)
		}
		return detail
	}
	return ""
}

// oneLine keeps a detail that quotes agent text, which may span lines, on
// its event's row.
// questionDetailLimit keeps a long question or answer to one readable line.
const questionDetailLimit = 120

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// chatKind names a chat's kind; a task's, the usual, is left out.
func chatKind(k store.TaskKind) string {
	if k == store.TaskKindChat {
		return string(k)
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
	if s.ResumedFrom != "" {
		detail += " resumed_from=" + s.ResumedFrom
	}
	if s.Ended() {
		detail += " ended"
	}
	return detail
}

func addEventsFlags(cmd *cobra.Command) {
	cmd.Flags().Int64("after", 0, "Print the events after this sequence number instead of the newest (--after 0 starts at the oldest)")
	cmd.Flags().Int("limit", 200, "Most events to print (at most 1000)")
	cmd.Flags().String("task", "", "Print only this task's events")
}

func init() {
	addEventsFlags(eventsCmd)
	rootCmd.AddCommand(eventsCmd)
}
