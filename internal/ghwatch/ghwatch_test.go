package ghwatch

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/column/hopper/internal/gh"
	"github.com/column/hopper/internal/pr"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/workflow"
)

type fakeGH struct {
	mu        sync.Mutex
	calls     []string
	prs       map[string]int // branch -> PR number
	rateLimit bool
	// apiErr fails the PR status query.
	apiErr string
}

func (f *fakeGH) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, strings.Join(args[:2], " "))
	if f.rateLimit {
		return nil, &gh.Error{Args: args, Stderr: "API rate limit exceeded", Err: errors.New("exit status 1")}
	}
	switch {
	case args[0] == "pr" && args[1] == "list":
		n := f.prs[args[slices.Index(args, "--head")+1]]
		if n == 0 {
			return []byte(`[]`), nil
		}
		return []byte(`[{"number":` + strconv.Itoa(n) + `,"url":"https://github.com/column/hopper/pull/` + strconv.Itoa(n) + `","state":"OPEN"}]`), nil
	case args[0] == "api" && f.apiErr != "":
		return nil, &gh.Error{Args: args, Stderr: f.apiErr, Err: errors.New("exit status 1")}
	case args[0] == "api":
		return []byte(`{"data":{"p0":{"pullRequest":{"number":5,"url":"https://github.com/column/hopper/pull/5","state":"OPEN",
			"headRefOid":"abc","mergeStateStatus":"BLOCKED","commits":{"nodes":[]}}}}}`), nil
	}
	return nil, errors.New("unexpected gh " + strings.Join(args, " "))
}

type applied struct {
	task   string
	number int
}

type fakeFlow struct {
	mu      sync.Mutex
	applied []applied
	failed  map[string]string
}

func (f *fakeFlow) GitHubFailed(_ context.Context, taskID string, err error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failed == nil {
		f.failed = map[string]string{}
	}
	f.failed[taskID] = err.Error()
	return nil
}

func (f *fakeFlow) PRRepoOf(t store.Task) (workflow.PRRepo, bool) {
	if t.Repo != "hopper" || t.Branch == "" {
		return workflow.PRRepo{}, false
	}
	return workflow.PRRepo{GitHub: "column/hopper", Branch: t.Branch}, true
}

func (f *fakeFlow) ApplyPR(_ context.Context, taskID string, now pr.Status) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.applied = append(f.applied, applied{task: taskID, number: now.Number})
	return nil
}

func setup(t *testing.T) (*store.Store, context.Context) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "hopper.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st, ctx
}

func TestPollFindsByBranchAndReadsInOneCall(t *testing.T) {
	st, ctx := setup(t)
	mk := func(title, repo, branch string, stage store.Stage) store.Task {
		task, err := st.CreateTask(ctx, store.Task{Title: title, Repo: repo, Branch: branch, Stage: stage})
		if err != nil {
			t.Fatal(err)
		}
		return *task
	}
	withPR := mk("has a PR", "hopper", "eng-1-a", store.StagePR)
	withoutPR := mk("no PR yet", "hopper", "eng-2-b", store.StagePR)
	mk("still coding", "hopper", "eng-3-c", store.StageCoding)
	mk("no github repo", "trellis", "eng-4-d", store.StagePR)

	f := &fakeGH{prs: map[string]int{"eng-1-a": 5}}
	flow := &fakeFlow{}
	w := New(Deps{Store: st, Flow: flow, GH: f, Interval: time.Hour})
	if err := w.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if want := []string{"pr list", "pr list", "api graphql"}; !slices.Equal(f.calls, want) {
		t.Errorf("gh calls = %v, want %v", f.calls, want)
	}
	want := []applied{{task: withPR.ID, number: 5}, {task: withoutPR.ID, number: 0}}
	slices.SortFunc(flow.applied, func(a, b applied) int { return strings.Compare(a.task, b.task) })
	slices.SortFunc(want, func(a, b applied) int { return strings.Compare(a.task, b.task) })
	if !slices.Equal(flow.applied, want) {
		t.Errorf("applied %+v, want %+v", flow.applied, want)
	}

	// A recorded PR is read by its number, not looked for again.
	if err := st.InTx(ctx, func(tx store.Tx) error {
		_, err := tx.SavePR(ctx, store.PR{TaskID: withPR.ID, Number: 5, URL: "https://github.com/column/hopper/pull/5", State: store.PROpen})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.calls = nil
	if err := w.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if want := []string{"pr list", "api graphql"}; !slices.Equal(f.calls, want) {
		t.Errorf("gh calls with one PR recorded = %v, want %v", f.calls, want)
	}
}

func TestRunPausesOnARateLimit(t *testing.T) {
	st, ctx := setup(t)
	if _, err := st.CreateTask(ctx, store.Task{Title: "t", Repo: "hopper", Branch: "eng-1-a", Stage: store.StagePR}); err != nil {
		t.Fatal(err)
	}
	f := &fakeGH{rateLimit: true}
	w := New(Deps{Store: st, Flow: &fakeFlow{}, GH: f, Interval: 10 * time.Millisecond, Pause: time.Hour})
	if err := w.Poll(ctx); !errors.Is(err, gh.ErrRateLimit) {
		t.Fatalf("Poll = %v, want a rate limit", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan error)
	f.calls = nil
	go func() { done <- w.Run(ctx) }()
	time.Sleep(200 * time.Millisecond)
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) != 1 {
		t.Errorf("%d gh calls in 200ms at a 10ms interval, want 1 before the pause", len(f.calls))
	}
}

func TestAFailedLookIsHandedToTheWorkflow(t *testing.T) {
	st, ctx := setup(t)
	withPR, err := st.CreateTask(ctx, store.Task{Title: "has a PR", Repo: "hopper", Branch: "eng-1-a", Stage: store.StagePR})
	if err != nil {
		t.Fatal(err)
	}
	withoutPR, err := st.CreateTask(ctx, store.Task{Title: "no PR yet", Repo: "hopper", Branch: "eng-2-b", Stage: store.StagePR})
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeGH{prs: map[string]int{"eng-1-a": 5}, apiErr: "GraphQL: Resource not accessible by personal access token"}
	flow := &fakeFlow{}
	w := New(Deps{Store: st, Flow: flow, GH: f, Interval: time.Hour})
	if err := w.Poll(ctx); err == nil || !strings.Contains(err.Error(), "Resource not accessible") {
		t.Errorf("Poll = %v", err)
	}
	if got := flow.failed[withPR.ID]; !strings.Contains(got, "Resource not accessible by personal access token") {
		t.Errorf("failed = %v", flow.failed)
	}
	if !slices.Equal(flow.applied, []applied{{task: withoutPR.ID}}) || len(flow.failed) != 1 {
		t.Errorf("applied %+v, failed %v; want the task with no PR applied as usual", flow.applied, flow.failed)
	}
}

func TestAnAdoptedPRIsReadByItsURLNotLookedForByBranch(t *testing.T) {
	st, ctx := setup(t)
	task, err := st.CreateTask(ctx, store.Task{Title: "adopted", Repo: "hopper", Branch: "eng-1-a", Stage: store.StagePR,
		PRURL: "https://github.com/column/hopper/pull/5"})
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeGH{prs: map[string]int{"eng-1-a": 9}}
	flow := &fakeFlow{}
	w := New(Deps{Store: st, Flow: flow, GH: f, Interval: time.Hour})
	if err := w.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if want := []string{"api graphql"}; !slices.Equal(f.calls, want) {
		t.Errorf("gh calls = %v, want %v", f.calls, want)
	}
	if want := []applied{{task: task.ID, number: 5}}; !slices.Equal(flow.applied, want) {
		t.Errorf("applied %+v, want %+v", flow.applied, want)
	}
}
