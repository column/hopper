package ingest

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/linear"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/testkit/fakelinear"
	"github.com/column/hopper/internal/validate"
	"github.com/column/hopper/internal/workflow"
)

type rig struct {
	t      *testing.T
	ctx    context.Context
	store  *store.Store
	flow   *workflow.Service
	fake   *fakelinear.Server
	poller *Poller
	now    time.Time
}

func newRig(t *testing.T) *rig {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "hopper.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	})
	cfg, err := config.Parse([]byte("default_repo: hopper\nrepos:\n  hopper: {path: /src/hopper}\n  column: {path: /src/column}\n"))
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, ctx: ctx, store: st, fake: fakelinear.New(t), now: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)}
	client := linear.New("lin_api_test")
	client.URL = r.fake.URL()
	clock := func() time.Time { return r.now }
	r.flow = workflow.New(workflow.Deps{Store: st, Linear: client, Config: cfg, Now: clock})
	r.poller = New(Deps{Store: st, Flow: r.flow, Linear: client, Interval: time.Minute, Now: clock})
	return r
}

func (r *rig) track(ref string) *store.Parent {
	r.t.Helper()
	p, err := r.flow.TrackParent(r.ctx, ref, "")
	if err != nil {
		r.t.Fatalf("track %s: %v", ref, err)
	}
	return p
}

func (r *rig) poll() {
	r.t.Helper()
	if err := r.poller.Poll(r.ctx); err != nil {
		r.t.Fatalf("poll: %v", err)
	}
}

func (r *rig) tasks() map[string]store.Task {
	r.t.Helper()
	tasks, err := r.store.ListTasks(r.ctx, store.TaskFilter{IncludeClosed: true})
	if err != nil {
		r.t.Fatal(err)
	}
	out := map[string]store.Task{}
	for _, t := range tasks {
		out[t.Ticket] = t
	}
	return out
}

func (r *rig) waits(taskID string) []string {
	r.t.Helper()
	var keys []string
	for _, w := range r.waitsOf(taskID, store.WaitBlockedBy) {
		keys = append(keys, w.Key)
	}
	return keys
}

// holds is the reasons a task is held on its ticket.
func (r *rig) holds(taskID string) []string {
	r.t.Helper()
	var reasons []string
	for _, w := range r.waitsOf(taskID, store.WaitTicket) {
		reasons = append(reasons, w.Reason)
	}
	return reasons
}

func (r *rig) waitsOf(taskID string, kind store.WaitKind) []store.Wait {
	r.t.Helper()
	waits, err := r.store.ListWaits(r.ctx, store.WaitFilter{TaskID: taskID, Kind: kind})
	if err != nil {
		r.t.Fatal(err)
	}
	return waits
}

func (r *rig) eventsOf(taskID string) []store.EventType {
	r.t.Helper()
	events, err := r.store.EventsAfter(r.ctx, 0, 10000)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []store.EventType
	for _, e := range events {
		if e.TaskID == taskID {
			out = append(out, e.Type)
		}
	}
	return out
}

func (r *rig) setStage(taskID string, stage store.Stage) {
	r.t.Helper()
	if _, err := r.store.UpdateTask(r.ctx, taskID, func(t *store.Task) error {
		t.Stage = stage
		return nil
	}); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) view(t store.Task) workflow.TaskView {
	r.t.Helper()
	v, err := r.flow.TaskView(r.ctx, t)
	if err != nil {
		r.t.Fatal(err)
	}
	return v
}

func keys(m map[string]store.Task) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// parentWithEveryKindOfChild sets up ENG-1 with one child of each kind ingest
// tells apart, and ENG-9 outside it blocking ENG-3.
func parentWithEveryKindOfChild(fake *fakelinear.Server) {
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "Phase 1", State: "In Progress"})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-9", Title: "Elsewhere", State: "In Review"})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-2", Title: "Ready", Parent: "ENG-1"})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-3", Title: "Blocked", Parent: "ENG-1", BlockedBy: []string{"ENG-9"}})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-4", Title: "For Ben", Parent: "ENG-1", Labels: []string{"human"}})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-5", Title: "Started", Parent: "ENG-1", State: "In Progress"})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-6", Title: "A phase", Parent: "ENG-1"})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-60", Title: "In the phase", Parent: "ENG-6"})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-7", Title: "Elsewhere too", Parent: "ENG-1", Labels: []string{"Repo:Trellis"}})
}

func TestAPassQueuesEligibleTicketsAndHoldsBlockedOnes(t *testing.T) {
	r := newRig(t)
	parentWithEveryKindOfChild(r.fake)
	p := r.track("eng-1")
	if p.Ticket != "ENG-1" || p.Title != "Phase 1" || p.Kind != store.ParentIssue {
		t.Fatalf("tracked %+v", p)
	}
	r.poll()

	tasks := r.tasks()
	if got := keys(tasks); !slices.Equal(got, []string{"ENG-2", "ENG-3", "ENG-7"}) {
		t.Fatalf("tasks for %v; want ENG-2, ENG-3 and ENG-7", got)
	}
	for ticket, task := range tasks {
		if task.Stage != store.StageQueued || task.ParentID != p.ID || task.Kind != store.TaskKindTask {
			t.Errorf("%s: %+v", ticket, task)
		}
	}
	if tasks["ENG-2"].Repo != "" || tasks["ENG-7"].Repo != "trellis" || tasks["ENG-2"].Title != "Ready" {
		t.Errorf("ENG-2 %+v, ENG-7 %+v", tasks["ENG-2"], tasks["ENG-7"])
	}
	if got := r.waits(tasks["ENG-3"].ID); !slices.Equal(got, []string{"ENG-9"}) {
		t.Errorf("ENG-3 waits on %v", got)
	}
	if v := r.view(tasks["ENG-3"]); v.State != task.Waiting || v.Reason != "Blocked by ENG-9" {
		t.Errorf("ENG-3 is %s: %s", v.State, v.Reason)
	}
	if v := r.view(tasks["ENG-2"]); v.State != task.Working || v.Reason != task.ReasonStarting {
		t.Errorf("ENG-2 is %s: %s", v.State, v.Reason)
	}

	r.poll()
	if got := len(r.tasks()); got != 3 {
		t.Errorf("a second pass made more tasks: %d", got)
	}
}

func TestABlockerResolvesWhenLinearSaysSoAndHopperIsDoneWithIt(t *testing.T) {
	r := newRig(t)
	parentWithEveryKindOfChild(r.fake)
	r.fake.AddIssue(fakelinear.Issue{Identifier: "ENG-8", Title: "Also blocking", State: "In Progress"})
	r.fake.AddIssue(fakelinear.Issue{Identifier: "ENG-10", Title: "Blocked twice", Parent: "ENG-1", BlockedBy: []string{"ENG-9", "ENG-8"}})
	if _, err := r.store.CreateTask(r.ctx, store.Task{Title: "hopper's ENG-8", Ticket: "ENG-8", Stage: store.StagePR}); err != nil {
		t.Fatal(err)
	}
	r.track("ENG-1")
	r.poll()
	blocked := r.tasks()["ENG-10"]
	if got := r.waits(blocked.ID); !slices.Equal(got, []string{"ENG-9", "ENG-8"}) {
		t.Fatalf("ENG-10 waits on %v", got)
	}

	r.fake.SetState("ENG-9", "Validation")
	r.fake.SetState("ENG-8", "Done")
	r.poll()
	if got := r.waits(blocked.ID); !slices.Equal(got, []string{"ENG-8"}) {
		t.Errorf("with ENG-8 done in Linear but open in hopper, ENG-10 waits on %v", got)
	}
	if got := r.waits(r.tasks()["ENG-3"].ID); got != nil {
		t.Errorf("ENG-3 still waits on %v", got)
	}

	if _, err := r.store.UpdateTask(r.ctx, r.tasks()["ENG-8"].ID, func(t *store.Task) error {
		t.Stage, t.ClosedAt = store.StageClosed, r.now
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	r.poll()
	if got := r.waits(blocked.ID); got != nil {
		t.Errorf("with hopper's ENG-8 closed, ENG-10 waits on %v", got)
	}

	r.fake.SetState("ENG-9", "In Progress")
	r.poll()
	if got := r.waits(blocked.ID); !slices.Equal(got, []string{"ENG-9"}) {
		t.Errorf("a blocker reopened in Linear: ENG-10 waits on %v", got)
	}
}

func TestATaskThatStartedLosesItsBlockers(t *testing.T) {
	r := newRig(t)
	parentWithEveryKindOfChild(r.fake)
	r.track("ENG-1")
	r.poll()
	blocked := r.tasks()["ENG-3"]
	if _, err := r.store.UpdateTask(r.ctx, blocked.ID, func(t *store.Task) error {
		t.Stage = store.StageCoding
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	r.fake.SetState("ENG-3", "In Progress")
	r.poll()
	if got := r.waits(blocked.ID); got != nil {
		t.Errorf("a started task still waits on %v", got)
	}
}

func TestLinearTitlesReachTasksAndParents(t *testing.T) {
	r := newRig(t)
	parentWithEveryKindOfChild(r.fake)
	p := r.track("ENG-1")
	r.poll()
	ready := r.tasks()["ENG-2"]
	if _, err := r.store.UpdateTask(r.ctx, ready.ID, func(t *store.Task) error {
		t.Stage = store.StageCoding
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	r.fake.SetTitle("ENG-2", "Ready, renamed")
	r.fake.SetTitle("ENG-1", "Phase one")
	r.fake.SetState("ENG-2", "In Progress")
	r.poll()
	if got := r.tasks()["ENG-2"]; got.Title != "Ready, renamed" || got.Stage != store.StageCoding {
		t.Errorf("ENG-2 = %+v", got)
	}
	if got, err := r.store.GetParent(r.ctx, p.ID); err != nil || got.Title != "Phase one" {
		t.Errorf("parent = %+v, %v", got, err)
	}
}

func TestAQueuedTasksRepoFollowsItsLabel(t *testing.T) {
	r := newRig(t)
	parentWithEveryKindOfChild(r.fake)
	r.track("ENG-1")
	r.poll()
	r.fake.SetLabels("ENG-7", "repo:hopper")
	r.poll()
	if got := r.tasks()["ENG-7"].Repo; got != "hopper" {
		t.Errorf("a fixed label: ENG-7 repo = %q", got)
	}
	r.fake.SetLabels("ENG-7")
	r.poll()
	if got := r.tasks()["ENG-7"].Repo; got != "" {
		t.Errorf("a removed label: ENG-7 repo = %q, want the default", got)
	}

	started := r.tasks()["ENG-2"]
	r.setStage(started.ID, store.StageCoding)
	r.fake.SetLabels("ENG-2", "repo:trellis")
	r.poll()
	if got := r.tasks()["ENG-2"].Repo; got != started.Repo {
		t.Errorf("a started task's repo became %q", got)
	}
}

func TestAParentsRepoIsWhereItsUnlabelledTicketsRun(t *testing.T) {
	r := newRig(t)
	parentWithEveryKindOfChild(r.fake)
	if _, err := r.flow.TrackParent(r.ctx, "ENG-1", "trellis"); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("a repo not in the config: %v", err)
	}
	p, err := r.flow.TrackParent(r.ctx, "ENG-1", "Column")
	if err != nil || p.Repo != "column" {
		t.Fatalf("track = %+v, %v", p, err)
	}
	r.poll()
	if got := r.tasks(); got["ENG-2"].Repo != "column" || got["ENG-7"].Repo != "trellis" {
		t.Errorf("ENG-2 runs in %q, want the parent's; ENG-7 in %q, want its label's", got["ENG-2"].Repo, got["ENG-7"].Repo)
	}
	if again := r.track("ENG-1"); again.Repo != "column" {
		t.Errorf("tracking it again lost its repo: %+v", again)
	}

	started := r.tasks()["ENG-3"]
	r.setStage(started.ID, store.StageCoding)
	if _, err := r.flow.SetParentRepo(r.ctx, "ENG-1", ""); err != nil {
		t.Fatal(err)
	}
	r.poll()
	if got := r.tasks(); got["ENG-2"].Repo != "" || got["ENG-3"].Repo != "column" {
		t.Errorf("after clearing: ENG-2 runs in %q, want the default; started ENG-3 in %q, want where it started", got["ENG-2"].Repo, got["ENG-3"].Repo)
	}
}

func TestIssuesAreReadBeforeProjects(t *testing.T) {
	r := newRig(t)
	r.fake.AddProject(fakelinear.Project{ID: "proj-1", SlugID: "89204bfeef75", Name: "Infra"})
	r.fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "Phase 1", State: "In Progress", Project: "proj-1"})
	r.fake.AddIssue(fakelinear.Issue{Identifier: "ENG-2", Title: "Under both", Parent: "ENG-1", Project: "proj-1"})
	project := r.track("https://linear.app/column-na/project/infra-89204bfeef75/overview")
	issue := r.track("ENG-1")
	if project.Kind != store.ParentProject || project.Title != "Infra" || project.Ticket != "" {
		t.Fatalf("project %+v", project)
	}
	r.poll()
	tasks := r.tasks()
	if len(tasks) != 1 || tasks["ENG-2"].ParentID != issue.ID {
		t.Errorf("tasks = %+v, want ENG-2 under %s", tasks, issue.ID)
	}
	want := []string{"IssueChildren", "IssueBlockers", "Viewer", "Comments", "ProjectIssues", "IssueBlockers", "Comments"}
	if got := r.fake.Ops(); !slices.Equal(got[2:], want) {
		t.Errorf("a pass ran %v", got[2:])
	}
}

// TestCommentsAreReadEachPassAndActedOnOnce: the key's user is read once; a
// comment on a ticket under two tracked parents nudges once; the cursor moves
// past what was read.
func TestCommentsAreReadEachPassAndActedOnOnce(t *testing.T) {
	r := newRig(t)
	r.fake.AddProject(fakelinear.Project{ID: "proj-1", SlugID: "89204bfeef75", Name: "Infra"})
	r.fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "Phase 1", State: "In Progress", Project: "proj-1"})
	r.fake.AddIssue(fakelinear.Issue{Identifier: "ENG-2", Title: "Under both", Parent: "ENG-1", Project: "proj-1"})
	issue := r.track("ENG-1")
	r.track("89204bfeef75")
	r.poll()
	task := r.tasks()["ENG-2"]
	r.fake.AddComment("ENG-2", fakelinear.Comment{Body: "Ben: change of plan", Mine: true})
	r.poll()
	r.poll()
	nudges, err := r.store.ListMessages(r.ctx, store.MessageFilter{TaskID: task.ID, Kind: workflow.MessageNudge})
	if err != nil {
		t.Fatal(err)
	}
	if len(nudges) != 1 {
		t.Errorf("%d nudges, want 1", len(nudges))
	}
	if n := count(r.fake.Ops(), "Viewer"); n != 1 {
		t.Errorf("the key's user was read %d times", n)
	}
	p, err := r.store.GetParent(r.ctx, issue.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := r.fake.Comments("ENG-2")[0].CreatedAt.Format(time.RFC3339Nano); p.CommentCursor != want {
		t.Errorf("cursor %q, want %q", p.CommentCursor, want)
	}
}

func count(ops []string, op string) int {
	n := 0
	for _, o := range ops {
		if o == op {
			n++
		}
	}
	return n
}

func TestATaskMadeByHandOnlyTakesItsTitle(t *testing.T) {
	r := newRig(t)
	parentWithEveryKindOfChild(r.fake)
	byHand, err := r.flow.CreateTask(r.ctx, workflow.NewTask{Title: "by hand", Ticket: "ENG-3", Repo: "hopper"})
	if err != nil {
		t.Fatal(err)
	}
	r.track("ENG-1")
	r.fake.SetLabels("ENG-3", "repo:trellis")
	r.poll()
	r.fake.SetState("ENG-3", "Backlog")
	r.poll()
	got := r.tasks()["ENG-3"]
	if got.ID != byHand.ID || got.ParentID != "" || got.Title != "Blocked" || got.Repo != "hopper" || got.Stage != store.StageQueued {
		t.Errorf("ENG-3 = %+v", got)
	}
	if w, h := r.waits(got.ID), r.holds(got.ID); w != nil || h != nil {
		t.Errorf("a task made by hand is held on %v and %v", w, h)
	}
}

func TestATicketThatIsNotReadyHoldsItsQueuedTask(t *testing.T) {
	r := newRig(t)
	parentWithEveryKindOfChild(r.fake)
	r.track("ENG-1")
	r.poll()
	ready := r.tasks()["ENG-2"]

	steps := []struct {
		name   string
		change func()
		holds  []string
	}{
		{"back to Backlog", func() { r.fake.SetState("ENG-2", "Backlog") }, []string{"Not in Todo (Backlog)"}},
		{"to Triage", func() { r.fake.SetState("ENG-2", "Triage") }, []string{"Not in Todo (Triage)"}},
		{"back to Todo", func() { r.fake.SetState("ENG-2", "Todo") }, nil},
		{"labelled human", func() { r.fake.SetLabels("ENG-2", "human") }, []string{"Labelled human in Linear"}},
		{"unlabelled", func() { r.fake.SetLabels("ENG-2") }, nil},
		{"started in Linear", func() { r.fake.SetState("ENG-2", "In Progress") }, nil},
		{"done", func() { r.fake.SetState("ENG-2", "Done") }, []string{"Not in Todo (done, cancelled or moved from ENG-1)"}},
		{"reopened", func() { r.fake.SetState("ENG-2", "Todo") }, nil},
		{"moved out of the parent", func() { r.fake.SetParent("ENG-2", "ENG-9") }, []string{"Not in Todo (done, cancelled or moved from ENG-1)"}},
		{"moved back", func() { r.fake.SetParent("ENG-2", "ENG-1") }, nil},
	}
	for _, step := range steps {
		step.change()
		r.poll()
		if got := r.holds(ready.ID); !slices.Equal(got, step.holds) {
			t.Fatalf("%s: ENG-2 is held on %v, want %v", step.name, got, step.holds)
		}
		if got := r.tasks()["ENG-2"]; got.Stage != store.StageQueued {
			t.Fatalf("%s: ENG-2 is %s", step.name, got.Stage)
		}
	}

	r.fake.SetState("ENG-2", "Backlog")
	r.poll()
	if v := r.view(r.tasks()["ENG-2"]); v.State != task.Waiting || v.Reason != "Not in Todo (Backlog)" {
		t.Errorf("a held task is %s: %s", v.State, v.Reason)
	}

	r.setStage(ready.ID, store.StageCoding)
	r.poll()
	if got := r.holds(ready.ID); got != nil {
		t.Errorf("a started task is held on %v", got)
	}
	r.fake.SetState("ENG-2", "Done")
	r.poll()
	if got, h := r.tasks()["ENG-2"], r.holds(ready.ID); got.Stage != store.StageCoding || h != nil {
		t.Errorf("a started task whose ticket is done: %s, held on %v", got.Stage, h)
	}
}

func TestATicketBackInTodoWithANewBlockerIsNeverFree(t *testing.T) {
	r := newRig(t)
	parentWithEveryKindOfChild(r.fake)
	r.track("ENG-1")
	r.poll()
	ready := r.tasks()["ENG-2"]
	r.fake.SetState("ENG-2", "Backlog")
	r.poll()
	before := len(r.eventsOf(ready.ID))

	r.fake.SetState("ENG-2", "Todo")
	r.fake.SetBlockedBy("ENG-2", "ENG-9")
	r.poll()
	if got, h := r.waits(ready.ID), r.holds(ready.ID); !slices.Equal(got, []string{"ENG-9"}) || h != nil {
		t.Errorf("ENG-2 waits on %v and is held on %v", got, h)
	}
	want := []store.EventType{store.EventWaitCreated, store.EventWaitEnded}
	if got := r.eventsOf(ready.ID)[before:]; !slices.Equal(got, want) {
		t.Errorf("events = %v, want the blocker's wait before the hold ends", got)
	}
}

func TestAQueuedTaskWhoseTicketStartedInLinearKeepsItsBlockersCurrent(t *testing.T) {
	r := newRig(t)
	parentWithEveryKindOfChild(r.fake)
	r.track("ENG-1")
	r.poll()
	blocked := r.tasks()["ENG-3"]
	r.fake.SetState("ENG-3", "In Progress")
	r.poll()
	if got := r.waits(blocked.ID); !slices.Equal(got, []string{"ENG-9"}) {
		t.Fatalf("ENG-3 waits on %v", got)
	}
	r.fake.SetState("ENG-9", "Done")
	r.poll()
	if got, h := r.waits(blocked.ID), r.holds(blocked.ID); got != nil || h != nil {
		t.Errorf("a resolved blocker: ENG-3 waits on %v, held on %v", got, h)
	}
}

func TestANewTicketWhoseBlockersAreUnknownStartsHeld(t *testing.T) {
	r := newRig(t)
	r.fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", State: "In Progress"})
	var related []string
	for n := 1000; n < 1501; n++ {
		id := fmt.Sprintf("ENG-%d", n)
		r.fake.AddIssue(fakelinear.Issue{Identifier: id, State: "Done"})
		related = append(related, id)
	}
	r.fake.AddIssue(fakelinear.Issue{Identifier: "ENG-2", Title: "Tangled", Parent: "ENG-1", Related: related})
	r.track("ENG-1")
	r.poll()
	tangled, ok := r.tasks()["ENG-2"]
	if !ok {
		t.Fatalf("no task for ENG-2: %v", keys(r.tasks()))
	}
	if got := r.waits(tangled.ID); !slices.Equal(got, []string{"unknown"}) {
		t.Fatalf("ENG-2 waits on %v", got)
	}
	if v := r.view(tangled); v.State != task.Waiting || v.Reason != "Blockers not read from Linear yet" {
		t.Errorf("ENG-2 is %s: %s", v.State, v.Reason)
	}

	r.poll()
	if got := r.waits(tangled.ID); !slices.Equal(got, []string{"unknown"}) {
		t.Errorf("still unknown: ENG-2 waits on %v", got)
	}
	r.fake.SetRelated("ENG-2")
	r.poll()
	if got := r.waits(tangled.ID); got != nil {
		t.Errorf("once read: ENG-2 waits on %v", got)
	}
}

func TestATicketMovedToAnotherTrackedParentFollows(t *testing.T) {
	r := newRig(t)
	parentWithEveryKindOfChild(r.fake)
	r.fake.AddIssue(fakelinear.Issue{Identifier: "ENG-30", Title: "Phase 2", State: "Todo"})
	first := r.track("ENG-1")
	second := r.track("ENG-30")
	r.poll()
	ready := r.tasks()["ENG-2"]
	if ready.ParentID != first.ID {
		t.Fatalf("ENG-2 = %+v", ready)
	}

	r.fake.SetParent("ENG-2", "ENG-30")
	before := len(r.eventsOf(ready.ID))
	for range 2 {
		r.poll()
		if got := r.tasks()["ENG-2"]; got.ParentID != second.ID || r.holds(ready.ID) != nil {
			t.Fatalf("ENG-2 = %+v, held on %v", got, r.holds(ready.ID))
		}
	}
	if got := r.eventsOf(ready.ID)[before:]; len(got) != 3 {
		t.Errorf("a move made %d events, want a hold, its end and the refile: %v", len(got), got)
	}
}

func TestUntrackingStopsIngestAndLeavesTasks(t *testing.T) {
	r := newRig(t)
	parentWithEveryKindOfChild(r.fake)
	p := r.track("ENG-1")
	r.poll()
	untracked, err := r.flow.UntrackParent(r.ctx, "eng-1")
	if err != nil {
		t.Fatal(err)
	}
	if untracked.ID != p.ID || untracked.Tracked() {
		t.Fatalf("untracked %+v", untracked)
	}
	r.fake.AddIssue(fakelinear.Issue{Identifier: "ENG-11", Title: "New", Parent: "ENG-1"})
	before := len(r.fake.Ops())
	r.poll()
	if got := keys(r.tasks()); !slices.Equal(got, []string{"ENG-2", "ENG-3", "ENG-7"}) {
		t.Errorf("tasks = %v", got)
	}
	if got := r.fake.Ops()[before:]; len(got) != 0 {
		t.Errorf("an untracked parent was read: %v", got)
	}
	if _, err := r.flow.UntrackParent(r.ctx, "ENG-1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("untrack twice: %v", err)
	}

	again := r.track("ENG-1")
	r.poll()
	if again.ID != p.ID || r.tasks()["ENG-11"].ParentID != p.ID {
		t.Errorf("tracked again as %s; ENG-11 = %+v", again.ID, r.tasks()["ENG-11"])
	}
}

func TestALookAtAParentUntrackedSinceIsDropped(t *testing.T) {
	r := newRig(t)
	parentWithEveryKindOfChild(r.fake)
	p := r.track("ENG-1")
	client := linear.New("lin_api_test")
	client.URL = r.fake.URL()
	parent, issues, err := client.IssueChildren(r.ctx, "ENG-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.flow.UntrackParent(r.ctx, "ENG-1"); err != nil {
		t.Fatal(err)
	}
	seen := workflow.Seen{Parent: *p, Linear: parent, Issues: issues}
	if err := r.flow.ApplyIssues(r.ctx, seen); err != nil {
		t.Fatal(err)
	}
	if got := r.tasks(); len(got) != 0 {
		t.Errorf("tasks after an untrack: %v", keys(got))
	}

	r.track("ENG-1")
	if err := r.flow.ApplyIssues(r.ctx, seen); err != nil {
		t.Fatal(err)
	}
	if got := keys(r.tasks()); !slices.Equal(got, []string{"ENG-2", "ENG-3", "ENG-7"}) {
		t.Errorf("tasks once tracked again: %v", got)
	}
}

func TestARateLimitStopsThePassAndPausesFiveMinutes(t *testing.T) {
	r := newRig(t)
	parentWithEveryKindOfChild(r.fake)
	r.fake.AddIssue(fakelinear.Issue{Identifier: "ENG-20", Title: "Phase 2", State: "In Progress"})
	r.fake.AddIssue(fakelinear.Issue{Identifier: "ENG-21", Title: "Later", Parent: "ENG-20"})
	r.track("ENG-1")
	r.track("ENG-20")
	before := len(r.fake.Ops())

	r.fake.RateLimit(1)
	err := r.poller.Poll(r.ctx)
	if !errors.Is(err, linear.ErrRateLimited) {
		t.Fatalf("poll: %v", err)
	}
	if got := r.fake.Ops()[before:]; !slices.Equal(got, []string{"IssueChildren"}) {
		t.Errorf("the pass went on after the rate limit: %v", got)
	}
	if got := r.poller.PausedUntil(); !got.Equal(r.now.Add(5 * time.Minute)) {
		t.Errorf("paused until %v", got)
	}

	r.now = r.now.Add(5*time.Minute - time.Second)
	before = len(r.fake.Ops())
	r.poll()
	if got := r.fake.Ops()[before:]; len(got) != 0 {
		t.Errorf("Linear was called while paused: %v", got)
	}
	r.now = r.now.Add(time.Second)
	r.poll()
	if got := keys(r.tasks()); !slices.Equal(got, []string{"ENG-2", "ENG-21", "ENG-3", "ENG-7"}) {
		t.Errorf("tasks after the pause = %v", got)
	}
}

func TestOneParentsErrorDoesNotStopTheOthers(t *testing.T) {
	r := newRig(t)
	parentWithEveryKindOfChild(r.fake)
	r.fake.AddIssue(fakelinear.Issue{Identifier: "ENG-30", Title: "Gone soon", State: "In Progress"})
	gone := r.track("ENG-30")
	if _, err := r.store.UpdateParent(r.ctx, gone.ID, store.EventParentUpdated, func(p *store.Parent) error {
		p.LinearID = "issue-deleted"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	r.track("ENG-1")
	err := r.poller.Poll(r.ctx)
	if err == nil || !errors.Is(err, linear.ErrNotFound) {
		t.Errorf("poll: %v", err)
	}
	if got := len(r.tasks()); got != 3 {
		t.Errorf("%d tasks, want ENG-1's 3", got)
	}
}

func TestRunPollsWhenAParentIsTracked(t *testing.T) {
	r := newRig(t)
	parentWithEveryKindOfChild(r.fake)
	r.poller.interval = time.Hour
	ctx, cancel := context.WithCancel(r.ctx)
	done := make(chan error, 1)
	go func() { done <- r.poller.Run(ctx) }()
	r.track("ENG-1")
	deadline := time.Now().Add(10 * time.Second)
	for len(r.tasks()) != 3 {
		if time.Now().After(deadline) {
			t.Fatalf("tracking did not start a pass; tasks %v", keys(r.tasks()))
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("run: %v", err)
	}
}

// TestABlockerWhosePRMergedNoLongerHolds: ENG-9 is hopper's own work, open in
// stage pr, so ENG-3 waits on it. Once its PR merges, ENG-3 is free while
// Linear still has ENG-9 In Review.
func TestABlockerWhosePRMergedNoLongerHolds(t *testing.T) {
	r := newRig(t)
	parentWithEveryKindOfChild(r.fake)
	r.fake.SetState("ENG-9", "Done")
	blocker, err := r.store.CreateTask(r.ctx, store.Task{Title: "Elsewhere", Ticket: "ENG-9", Repo: "hopper", Stage: store.StagePR})
	if err != nil {
		t.Fatal(err)
	}
	r.track("ENG-1")
	r.poll()
	blocked := r.tasks()["ENG-3"]
	if got := r.waits(blocked.ID); !slices.Equal(got, []string{"ENG-9"}) {
		t.Fatalf("with ENG-9 open in hopper, ENG-3 waits on %v", got)
	}
	r.fake.SetState("ENG-9", "In Review")
	save := func(state store.PRState) {
		t.Helper()
		if err := r.store.InTx(r.ctx, func(tx store.Tx) error {
			_, err := tx.SavePR(r.ctx, store.PR{TaskID: blocker.ID, Number: 3, URL: "https://github.com/column/hopper/pull/3", State: state})
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	save(store.PROpen)
	r.poll()
	if got := r.waits(blocked.ID); !slices.Equal(got, []string{"ENG-9"}) {
		t.Fatalf("with ENG-9's PR open, ENG-3 waits on %v", got)
	}
	save(store.PRMerged)
	r.poll()
	if got := r.waits(blocked.ID); got != nil {
		t.Errorf("with ENG-9's PR merged and the ticket In Review, ENG-3 waits on %v", got)
	}
}
