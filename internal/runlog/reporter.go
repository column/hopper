package runlog

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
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

// SaveFileFunc sends the daemon a file of a step to keep: its full output,
// or a terraform plan's plan file.
type SaveFileFunc func(ctx context.Context, runID string, kind workflow.RunFileKind, data []byte) error

// Reporter sends the daemon every change to the run log, in step order, and
// retries what it could not send, so a result reaches the agent even if the
// daemon was away when the step ended. A step's files go before its result,
// so the result can name them.
type Reporter struct {
	log      *Log
	post     PostFunc
	save     SaveFileFunc
	plans    *run.PlanSealer
	wake     chan struct{}
	interval time.Duration
}

func NewReporter(
	log *Log,
	post PostFunc,
	save SaveFileFunc,
	plans *run.PlanSealer,
) *Reporter {
	return &Reporter{log: log, post: post, save: save, plans: plans, wake: make(chan struct{}, 1), interval: reportRetry}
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
		err := r.saveFiles(ctx, e)
		if err == nil {
			err = r.post(ctx, e.RunID, e.Report())
		}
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
	if e.Decision == DecisionPlanRead {
		rep.By = workflow.AnswerByAuto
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

// saveFiles sends a finished step's files: the end of its output, unless it
// ran on pci, and a terraform plan's plan file. A file the daemon refuses is
// left on the laptop.
func (r *Reporter) saveFiles(ctx context.Context, e Entry) error {
	if r.save == nil || !e.State.Final() || e.StdoutPath == "" {
		return nil
	}
	base := strings.TrimSuffix(e.StdoutPath, ".stdout")
	var files []stepFile
	if e.Site != string(run.SitePCI) {
		files = append(files, stepFile{workflow.RunFileOutput, base + ".output", workflow.FullOutputLimit})
	}
	files = append(files, stepFile{workflow.RunFilePlan, base + "." + string(workflow.RunFilePlan), run.MaxPlanBytes})
	// The plan file goes after the output, sealed with the digest of the
	// output as sent, so an apply's card can check what it shows.
	var output []byte
	for _, f := range files {
		data, cut, err := readEnd(f.path, f.limit)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if data, err = r.prepareFile(e, f.kind, data, cut, output); err != nil {
			slog.Warn("a run file stays on the laptop", "request", e.RequestID, "step", e.Step, "kind", f.kind, "err", err)
			continue
		}
		if f.kind == workflow.RunFileOutput {
			output = data
		}
		err = r.save(ctx, e.RunID, f.kind, data)
		var apiErr *api.Error
		if errors.As(err, &apiErr) && (apiErr.Code == api.CodeInvalidParams || apiErr.Code == api.CodeNotFound) {
			slog.Warn("the daemon refused a run file; it stays on the laptop", "request", e.RequestID, "step", e.Step, "kind", f.kind, "err", err)
			continue
		}
		if err != nil {
			return fmt.Errorf("send the %s of %s step %d: %w", f.kind, e.RequestID, e.Step, err)
		}
	}
	return nil
}

// prepareFile is the file as the devbox keeps it: an output cut to its end,
// with a note that it was cut, or a plan file sealed with the laptop's key
// and the digest of the output sent.
func (r *Reporter) prepareFile(
	e Entry,
	kind workflow.RunFileKind,
	data []byte,
	cut int64,
	output []byte,
) ([]byte, error) {
	if kind == workflow.RunFileOutput {
		if cut > 0 {
			data = append([]byte(run.OutputCutNote(cut)), data...)
		}
		return data, nil
	}
	if cut > 0 {
		return nil, fmt.Errorf("the plan file is over %d MB", run.MaxPlanBytes>>20)
	}
	if r.plans == nil {
		return nil, errors.New("this laptop has no plan key")
	}
	return r.plans.Seal(e.RequestID, e.Step, data, output)
}

type stepFile struct {
	kind  workflow.RunFileKind
	path  string
	limit int
}

// readEnd reads the last limit bytes of the file, and how many bytes
// before them it cut.
func readEnd(path string, limit int) ([]byte, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, 0, fmt.Errorf("stat %s: %w", path, err)
	}
	over := max(info.Size()-int64(limit), 0)
	if over > 0 {
		if _, err := f.Seek(over, io.SeekStart); err != nil {
			return nil, 0, fmt.Errorf("seek %s: %w", path, err)
		}
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)))
	if err != nil {
		return nil, 0, fmt.Errorf("read %s: %w", path, err)
	}
	return data, over, nil
}
