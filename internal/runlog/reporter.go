package runlog

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"time"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/pci"
	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/workflow"
)

const reportRetry = 10 * time.Second

// PostFunc sends one step's report to the daemon: as output while the step
// runs, and as a result once it has ended.
type PostFunc func(ctx context.Context, runID string, rep workflow.StepReport) error

// Reporter sends the daemon every change to the run log, in step order, and
// retries what it could not send, so a result reaches the agent even if the
// daemon was away when the step ended.
type Reporter struct {
	log      *Log
	post     PostFunc
	wake     chan struct{}
	interval time.Duration
}

func NewReporter(log *Log, post PostFunc) *Reporter {
	return &Reporter{log: log, post: post, wake: make(chan struct{}, 1), interval: reportRetry}
}

// Wake asks for the run log to be reported now.
func (r *Reporter) Wake() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *Reporter) Run(ctx context.Context) error {
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		if err := r.Poll(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("report runs to the daemon; will retry", "retry_in", r.interval, "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-r.wake:
		case <-ticker.C:
		}
	}
}

// Poll reports every unreported change. A request whose step could not be
// reported holds back its later steps until the next try. A report the
// daemon refuses as invalid or unknown is dropped, since it never will.
func (r *Reporter) Poll(ctx context.Context) error {
	entries, err := r.log.ListUnreported(ctx)
	if err != nil {
		return err
	}
	omittedFirst(entries)
	held := map[string]bool{}
	var errs []error
	for _, e := range entries {
		if held[e.RequestID] {
			continue
		}
		err := r.post(ctx, e.RunID, e.Report())
		var apiErr *api.Error
		switch {
		case err == nil:
			slog.Info("reported run step", "request", e.RequestID, "step", e.Step, "state", e.State)
		case errors.As(err, &apiErr) && (apiErr.Code == api.CodeInvalidParams || apiErr.Code == api.CodeNotFound):
			slog.Error("the daemon refused a run step report; dropping it", "request", e.RequestID, "step", e.Step, "state", e.State, "err", err)
		default:
			held[e.RequestID] = true
			errs = append(errs, fmt.Errorf("report %s step %d: %w", e.RequestID, e.Step, err))
			continue
		}
		if err := r.log.MarkReported(ctx, e.RunID, e.Version); err != nil {
			return err
		}
	}
	return errors.Join(errs...)
}

// omittedFirst sends a run's left-out steps ahead of its other steps. They
// are Ben's decisions, final from the start, and the daemon must have them
// before an earlier step's failure marks every later step skipped.
func omittedFirst(entries []Entry) {
	slices.SortStableFunc(entries, func(a, b Entry) int {
		return cmp.Or(cmp.Compare(a.RequestID, b.RequestID), cmp.Compare(rank(a), rank(b)))
	})
}

func rank(e Entry) int {
	if e.State == store.RunOmitted {
		return 0
	}
	return 1
}

// Report is what the daemon is told of the step. A pci step's summary that
// trips the output scan stays on the laptop.
func (e Entry) Report() workflow.StepReport {
	rep := workflow.StepReport{
		State:      e.State,
		StartedAt:  e.StartedAt,
		EndedAt:    e.EndedAt,
		ExitCode:   e.ExitCode,
		Summary:    e.Summary,
		RunGrantID: e.RunGrantID,
	}
	if e.Withheld() {
		rep.Summary = pci.Withheld
	}
	if e.StdoutPath != "" {
		rep.OutputRef = filepath.Dir(e.StdoutPath)
	}
	return rep
}

// Withheld reports whether a pci step's summary looks like it holds a card
// number or a credential, so it is kept from the daemon.
func (e Entry) Withheld() bool {
	if e.Site != string(run.SitePCI) {
		return false
	}
	_, hit := pci.Scan(e.Summary)
	return hit || e.Summary == pci.Withheld
}
