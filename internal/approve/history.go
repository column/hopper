package approve

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/runlog"
	"github.com/column/hopper/internal/store"
)

// StepOutput is where one step's output is kept and how far the step has
// got. Files are read in order; until the step starts there are none.
type StepOutput struct {
	Files     []string
	State     store.RunState
	ExitCode  *int
	StartedAt time.Time
	EndedAt   time.Time
}

func (o StepOutput) Final() bool { return o.State.Final() }

func (s *Service) StepOutput(
	ctx context.Context,
	requestID string,
	step int,
) (StepOutput, error) {
	e, err := s.stepEntry(ctx, requestID, step)
	if errors.Is(err, runlog.ErrNotFound) {
		return StepOutput{}, fmt.Errorf("%s step %d has not been decided here: %w", requestID, step, ErrNotFound)
	}
	if err != nil {
		return StepOutput{}, err
	}
	out := StepOutput{State: e.State, ExitCode: e.ExitCode, StartedAt: e.StartedAt, EndedAt: e.EndedAt}
	if e.StdoutPath == "" {
		return out, nil
	}
	files := stepFiles(s.runDir(requestID), step)
	out.Files = []string{files.Output}
	if _, err := os.Stat(files.Output); errors.Is(err, os.ErrNotExist) && out.Final() {
		// Steps run before hopper kept both streams in one file.
		out.Files = []string{e.StdoutPath, e.StderrPath}
	}
	return out, nil
}

// History is every run of the task this laptop decided, newest first, as Ben
// was shown it and as its steps ended. It reads only this laptop's records,
// so it outlives the daemon's copy and a restart of hopper up.
func (s *Service) History(ctx context.Context, taskID string) ([]RunStatus, error) {
	decided, err := s.queryApprovals(ctx, `
SELECT `+approvalColumns+`
FROM approval
WHERE task_id = ?
ORDER BY at, step`, taskID)
	if err != nil {
		return nil, err
	}
	var (
		order []string
		first = map[string]approval{}
	)
	for _, a := range decided {
		if _, ok := first[a.RequestID]; !ok {
			first[a.RequestID] = a
			order = append(order, a.RequestID)
		}
	}
	runs := make([]RunStatus, 0, len(order))
	for _, id := range order {
		entries, err := s.log.ListRequest(ctx, id)
		if err != nil {
			return nil, err
		}
		runs = append(runs, s.pastRun(first[id], entries))
	}
	slices.SortFunc(runs, func(a, b RunStatus) int {
		return cmp.Or(b.DecidedAt.Compare(a.DecidedAt), cmp.Compare(a.ID, b.ID))
	})
	return runs, nil
}

func (s *Service) pastRun(a approval, entries []runlog.Entry) RunStatus {
	logged := map[int]runlog.Entry{}
	for _, e := range entries {
		logged[e.Step] = e
	}
	commands, _ := a.Run.Compose()
	st := RunStatus{
		ID:        a.RequestID,
		TaskID:    a.TaskID,
		DecidedAt: a.At,
		Site:      a.Run.Site,
		Reason:    a.Run.Reason,
		Evidence:  a.Run.Evidence,
		Expected:  a.Run.Expected,
		Digest:    a.Digest,
	}
	for i, step := range a.Run.Steps {
		ss := StepStatus{Step: i + 1, Tool: step.Tool, Capture: step.Capture, State: StepState(store.RunSkipped), Summary: "not run"}
		if i < len(commands) {
			ss.Action, ss.Argv = commands[i].Action.String(), commands[i].Argv
		}
		if e, ok := logged[i+1]; ok {
			ss.RunID, ss.State, ss.Argv, ss.ExitCode, ss.Summary = e.RunID, StepState(e.State), e.Argv, e.ExitCode, e.Summary
			ss.StartedAt, ss.EndedAt, ss.Reported = e.StartedAt, e.EndedAt, e.ReportedVersion == e.Version
			ss.Resolved, ss.Decision = decodeResolved(e.Target), e.Decision
			if e.StdoutPath != "" {
				ss.OutputDir = s.runDir(a.RequestID)
			}
		}
		st.Steps = append(st.Steps, ss)
	}
	return st
}

func decodeResolved(target json.RawMessage) *run.Resolved {
	var r run.Resolved
	if json.Unmarshal(target, &r) != nil || r == (run.Resolved{}) {
		return nil
	}
	return &r
}
