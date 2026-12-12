package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

// FullOutputLimit is how much of the end of a step's output the devbox
// keeps, where the agent can read it.
const FullOutputLimit = 256 << 10

// RunFileKind is a file of a step the laptop sends the daemon to keep.
type RunFileKind string

const (
	// RunFileOutput is the step's output, both streams in the order they
	// arrived, byte for byte up to FullOutputLimit; a longer one keeps its
	// last FullOutputLimit bytes under run.OutputCutNote.
	RunFileOutput RunFileKind = "output"
	// RunFilePlan is a terraform plan step's saved plan file, sealed with a
	// key only the laptop holds: it carries state the devbox must not read.
	RunFilePlan RunFileKind = "tfplan"
)

// RunFile is where the daemon keeps a file of a step.
type RunFile struct {
	Path  string `json:"path"`
	Bytes int    `json:"bytes"`
}

// runFilePath is where the file is kept, whether or not it exists.
func (s *Service) runFilePath(
	requestID string,
	step int,
	kind RunFileKind,
) string {
	return filepath.Join(s.runsDir, requestID, fmt.Sprintf("step-%d.%s", step, kind))
}

// SaveRunFile keeps a step's full output, or a terraform plan step's plan
// file, under the run's directory. A pci step's output stays on the laptop.
func (s *Service) SaveRunFile(
	ctx context.Context,
	runID string,
	kind RunFileKind,
	data []byte,
) (*RunFile, error) {
	if s.runsDir == "" {
		return nil, errors.New("this daemon keeps no run files")
	}
	step, err := s.store.GetRun(ctx, runID)
	if err != nil {
		return nil, err
	}
	switch kind {
	case RunFileOutput:
		if step.Site == string(run.SitePCI) {
			return nil, validate.Errorf("a pci step's output stays on the laptop")
		}
		if len(data) > RunFileLimit(kind) {
			return nil, validate.Errorf("an output file is at most %d bytes, not %d", RunFileLimit(kind), len(data))
		}
	case RunFilePlan:
		if !isTerraformPlan(*step) {
			return nil, validate.Errorf("step %d of %s is not a terraform plan, so it has no plan file", step.Step, step.RequestID)
		}
		if len(data) == 0 || len(data) > RunFileLimit(kind) {
			return nil, validate.Errorf("a sealed plan file is 1 to %d bytes, not %d", RunFileLimit(kind), len(data))
		}
	default:
		return nil, validate.Errorf("a run file is %s or %s, not %q", RunFileOutput, RunFilePlan, kind)
	}
	path := s.runFilePath(step.RequestID, step.Step, kind)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("make %s: %w", filepath.Dir(path), err)
	}
	if err := writeFileAtomic(path, data); err != nil {
		return nil, err
	}
	slog.Info("saved a run file", "request", step.RequestID, "step", step.Step, "kind", kind, "bytes", len(data))
	return &RunFile{Path: path, Bytes: len(data)}, nil
}

// RunFileLimit is the largest file of the kind the daemon keeps.
func RunFileLimit(kind RunFileKind) int {
	if kind == RunFilePlan {
		return run.MaxSealedPlanBytes
	}
	return FullOutputLimit + run.OutputCutNoteLimit
}

// PlanFile is the sealed plan file of a terraform plan step, for the laptop
// to open and send to the bastion with the apply Ben approved.
func (s *Service) PlanFile(
	ctx context.Context,
	requestID string,
	step int,
) ([]byte, error) {
	return s.readRunFile(requestID, step, RunFilePlan)
}

// RunOutput is the full output the devbox keeps of a step, for the card of
// an apply to show the plan it applies.
func (s *Service) RunOutput(
	ctx context.Context,
	requestID string,
	step int,
) ([]byte, error) {
	return s.readRunFile(requestID, step, RunFileOutput)
}

func (s *Service) readRunFile(
	requestID string,
	step int,
	kind RunFileKind,
) ([]byte, error) {
	if s.runsDir == "" {
		return nil, errors.New("this daemon keeps no run files")
	}
	data, err := os.ReadFile(s.runFilePath(requestID, step, kind))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("the %s of %s step %d: %w", kind, requestID, step, store.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("read the %s of %s step %d: %w", kind, requestID, step, err)
	}
	return data, nil
}

// outputFiles are the steps of v whose full output the daemon keeps, by
// step number.
func (s *Service) outputFiles(v RunView) map[int]string {
	files := map[int]string{}
	if s.runsDir == "" {
		return files
	}
	for _, st := range v.Steps {
		path := s.runFilePath(v.ID, st.Step, RunFileOutput)
		if _, err := os.Stat(path); err == nil {
			files[st.Step] = path
		}
	}
	return files
}

func isTerraformPlan(st store.Run) bool {
	return st.Tool == string(run.ToolTerraform) && len(st.Argv) > 2 && st.Argv[2] == run.TerraformPlan
}

// pinPlans gives each terraform apply step the plan it names: a plan run of
// the same task that succeeded, on the same commit and root, whose plan file
// and output the devbox keeps. The sealed plan file's sha256 goes into the
// step's arguments, so Ben's approval binds that file.
func (s *Service) pinPlans(
	ctx context.Context,
	sessionID string,
	r *run.Request,
) error {
	for i := range r.Steps {
		step := &r.Steps[i]
		step.Plan = nil
		planRun := step.PlanRun()
		if planRun == "" {
			continue
		}
		sess, err := s.liveSession(ctx, sessionID)
		if err != nil {
			return err
		}
		plan, err := s.savedPlan(ctx, sess.TaskID, planRun, step.Target)
		if err != nil {
			return validate.Errorf("step %d: %s", i+1, err)
		}
		step.Plan = plan
	}
	return nil
}

func (s *Service) savedPlan(
	ctx context.Context,
	taskID, requestID string,
	target run.Target,
) (*run.PlanRef, error) {
	v, _, err := s.runView(ctx, requestID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, validate.Errorf("there is no run %s", requestID)
	}
	if err != nil {
		return nil, err
	}
	if v.TaskID != taskID {
		return nil, validate.Errorf("run %s is another task's", requestID)
	}
	var planned []int
	for i, step := range v.Run.Steps {
		if step.TerraformMode() == run.TerraformPlan {
			planned = append(planned, i)
		}
	}
	if len(planned) != 1 {
		return nil, validate.Errorf("run %s has %d terraform plan steps; an apply names a run with exactly one", requestID, len(planned))
	}
	i := planned[0]
	planStep, st := v.Run.Steps[i], v.Steps[i]
	if st.State != store.RunSucceeded {
		return nil, validate.Errorf("the plan in run %s is %s, not succeeded", requestID, st.State)
	}
	if planStep.Target != target {
		return nil, validate.Errorf("run %s planned %s at %s; the apply's target must be the same repo, ref and root",
			requestID, planStep.Target.Root, planStep.Target.Ref)
	}
	data, err := s.PlanFile(ctx, requestID, st.Step)
	if errors.Is(err, store.ErrNotFound) {
		return nil, validate.Errorf("the devbox has no plan file for run %s; plan again", requestID)
	}
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(s.runFilePath(requestID, st.Step, RunFileOutput)); err != nil {
		return nil, validate.Errorf("the devbox has no output of the plan in run %s for Ben to read; plan again", requestID)
	}
	sum := sha256.Sum256(data)
	return &run.PlanRef{Run: requestID, Step: st.Step, SHA256: hex.EncodeToString(sum[:])}, nil
}
