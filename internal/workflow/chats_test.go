package workflow

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/column/hopper/internal/brief"
	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/linear"
	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/testkit/fakelinear"
	"github.com/column/hopper/internal/validate"
)

// newChatRig is a start rig whose clock starts at the store's, which stamps
// when chats are made, and whose StopSession ends sessions in the store.
func newChatRig(t *testing.T, yaml string) *startRig {
	t.Helper()
	r := newStartRig(t, yaml)
	r.now = time.Now()
	r.restart()
	return r
}

func (r *startRig) stopped() []string {
	r.t.Helper()
	sessions, err := r.store.ListSessions(r.ctx, store.SessionFilter{IncludeEnded: true})
	if err != nil {
		r.t.Fatal(err)
	}
	var ended []string
	for _, s := range sessions {
		if s.Ended() {
			ended = append(ended, s.TaskID)
		}
	}
	return ended
}

func (r *startRig) spares() []store.Chat {
	r.t.Helper()
	spares, err := r.store.ListChats(r.ctx, store.ChatFilter{Spare: true})
	if err != nil {
		r.t.Fatal(err)
	}
	return spares
}

func (r *startRig) pollSpare() {
	r.t.Helper()
	if err := r.flow.PollSpare(r.ctx); err != nil {
		r.t.Logf("poll spare: %v", err)
	}
}

func (r *startRig) liveSession(taskID string) *store.Session {
	r.t.Helper()
	sessions, err := r.store.ListSessions(r.ctx, store.SessionFilter{TaskID: taskID})
	if err != nil || len(sessions) != 1 {
		r.t.Fatalf("sessions of %s = %+v, %v; want one", taskID, sessions, err)
	}
	return &sessions[0]
}

func TestNewChatClaimsTheSpareAndAnotherIsMade(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "spare: {repo: hopper}\n")
	latest := r.origin.Commit("main", "after the clone", nil)

	r.pollSpare()
	spares := r.spares()
	if len(spares) != 1 {
		t.Fatalf("spares = %+v, want one", spares)
	}
	first := r.task(spares[0].TaskID)
	if first.Kind != store.TaskKindChat || first.Stage != "" || first.Worktree != filepath.Join(r.worktrees, "hopper", first.ID) {
		t.Errorf("spare = %+v", first)
	}
	if got := r.origin.Head(first.Worktree, "HEAD"); got != latest {
		t.Errorf("the spare is at %s, want origin/HEAD %s", got, latest)
	}
	if a, err := r.store.GetAgent(r.ctx, first.ID, store.SessionRoleMain); err != nil || a.Harness != "claude" {
		t.Errorf("the spare's agent = %+v, %v; want claude", a, err)
	}
	r.pollSpare()
	if len(r.spares()) != 1 || len(r.started) != 1 {
		t.Errorf("a second poll made another spare: %+v, started %v", r.spares(), r.started)
	}

	claimed, err := r.flow.NewChat(r.ctx, "hopper")
	if err != nil {
		t.Fatal(err)
	}
	if claimed.ID != first.ID {
		t.Errorf("new chat %s, want the spare %s", claimed.ID, first.ID)
	}
	if c, err := r.store.GetChat(r.ctx, first.ID); err != nil || c.Spare || c.ClaimedAt.IsZero() {
		t.Errorf("chat = %+v, %v; want claimed", c, err)
	}
	select {
	case <-r.flow.spareWake:
	default:
		t.Error("claiming the spare did not wake the spare loop")
	}
	r.pollSpare()
	spares = r.spares()
	if len(spares) != 1 || spares[0].TaskID == first.ID {
		t.Errorf("spares after the claim = %+v, want a new one", spares)
	}
	checkVerdict(t, r.view(first.ID), task.NeedsYou, task.ReasonYourTurn)
}

func TestNewChatWithoutASpareStartsOneAndDoesNotCountAgainstTheCap(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "default_repo: hopper\nconcurrency: 1\n")
	chat, err := r.flow.NewChat(r.ctx, "hopper")
	if err != nil {
		t.Fatal(err)
	}
	if chat.Kind != store.TaskKindChat || chat.Repo != "hopper" || chat.Worktree == "" || !slices.Contains(r.started, chat.ID) {
		t.Errorf("chat = %+v, started %v", chat, r.started)
	}
	if c, err := r.store.GetChat(r.ctx, chat.ID); err != nil || c.Spare {
		t.Errorf("chat row = %+v, %v", c, err)
	}
	if len(r.spares()) != 0 {
		t.Errorf("a spare was made with no spare repo: %+v", r.spares())
	}
	queued := r.queue("ENG-1", "x")
	r.poll()
	if r.task(queued.ID).Stage != store.StageCoding {
		t.Errorf("the chat held a task out of the cap: %+v", r.task(queued.ID))
	}
	if _, err := r.flow.NewChat(r.ctx, "nope"); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("a chat in an unknown repo: %v", err)
	}
}

func TestStaleAndBrokenSparesAreReplaced(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "spare: {repo: hopper, max_age: 30m}\n")
	broken, _, err := r.store.CreateChat(r.ctx, store.Task{Title: chatTitle, Repo: "hopper"}, true)
	if err != nil {
		t.Fatal(err)
	}
	r.pollSpare()
	spares := r.spares()
	if len(spares) != 1 || spares[0].TaskID == broken.ID {
		t.Fatalf("spares = %+v; the row a stopped daemon left should be gone", spares)
	}
	if got := r.task(broken.ID); got.ClosedAt.IsZero() {
		t.Errorf("the broken spare is open: %+v", got)
	}
	old := r.task(spares[0].TaskID)

	r.now = r.now.Add(31 * time.Minute)
	r.pollSpare()
	spares = r.spares()
	if len(spares) != 1 || spares[0].TaskID == old.ID {
		t.Fatalf("spares = %+v; the old one should be replaced", spares)
	}
	if got := r.task(old.ID); got.ClosedAt.IsZero() {
		t.Errorf("the old spare is open: %+v", got)
	}
	if !slices.Contains(r.stopped(), old.ID) {
		t.Errorf("the old spare's session was not stopped: %v", r.stopped())
	}
	if _, err := os.Stat(old.Worktree); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the old spare's worktree is still there: %v", err)
	}
}

func TestAChatThatDoesNotStartIsDropped(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "default_repo: hopper\nspare: {repo: hopper}\n")
	r.startErr = errors.New("tmux is gone")
	if _, err := r.flow.NewChat(r.ctx, "hopper"); err == nil || !strings.Contains(err.Error(), "tmux is gone") {
		t.Errorf("new chat: %v", err)
	}
	r.pollSpare()
	tasks, err := r.store.ListTasks(r.ctx, store.TaskFilter{})
	if err != nil || len(tasks) != 0 {
		t.Errorf("open tasks after failed starts = %+v, %v", tasks, err)
	}
	entries, _ := os.ReadDir(filepath.Join(r.worktrees, "hopper"))
	if len(entries) != 0 {
		t.Errorf("worktrees left behind: %v", entries)
	}

	r.startErr = nil
	r.pollSpare()
	if len(r.spares()) != 0 {
		t.Error("a spare was tried again before its backoff")
	}
	r.now = r.now.Add(spareBackoff)
	r.pollSpare()
	if len(r.spares()) != 1 {
		t.Error("no spare after the backoff")
	}
}

// TestAChatKeepsABriefButIsNotReviewed: a chat's turn is held once for its
// brief, as a task's is, but a turn that ends with nothing asked raises no
// review.
func TestAChatKeepsABriefButIsNotReviewed(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "default_repo: hopper\n")
	chat, err := r.flow.NewChat(r.ctx, "hopper")
	if err != nil {
		t.Fatal(err)
	}
	sess := r.liveSession(chat.ID)
	block, err := r.flow.BeforeTurnEnd(r.ctx, sess.ID)
	if err != nil || !strings.Contains(block, "hopper brief set --title") {
		t.Errorf("before turn end with no brief: %q, %v; want the brief command with a title", block, err)
	}
	f := brief.Fields{Goal: "- Find why the e2e job is slow\n- So CI stops timing out", Status: "- The job waits on tmux\n- Next: time it"}
	if _, err := r.flow.SetBrief(r.ctx, sess.ID, f); err != nil {
		t.Fatal(err)
	}
	if block, err := r.flow.BeforeTurnEnd(r.ctx, sess.ID); err != nil || block != "" {
		t.Errorf("before turn end with the brief written: %q, %v", block, err)
	}
	if err := r.flow.AfterTurnEnd(r.ctx, sess.ID); err != nil {
		t.Fatal(err)
	}
	if open := r.openRequests(chat.ID); len(open) != 0 {
		t.Errorf("a chat's turn end raised %+v", open)
	}
}

// The land command runs hopper land check in every hopper session; a chat has
// nothing to approve, so its check passes.
func TestAChatPassesTheLandCheck(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "default_repo: hopper\n")
	chat, err := r.flow.NewChat(r.ctx, "hopper")
	if err != nil {
		t.Fatal(err)
	}
	check, err := r.flow.LandCheck(r.ctx, r.liveSession(chat.ID).ID)
	if err != nil || !check.Approved {
		t.Errorf("land check in a chat = %+v, %v; want approved", check, err)
	}
}

// briefTitled is a valid brief that names the chat title.
func briefTitled(title string) brief.Fields {
	return brief.Fields{Title: title, Goal: "- g", Status: "- s"}
}

func TestBriefTitlesChatAndSay(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "default_repo: hopper\n")
	chat, err := r.flow.NewChat(r.ctx, "hopper")
	if err != nil {
		t.Fatal(err)
	}
	sess := r.liveSession(chat.ID)
	if _, err := r.flow.SetBrief(r.ctx, sess.ID, briefTitled("  Why is CI slow?  ")); err != nil {
		t.Fatal(err)
	}
	if got := r.task(chat.ID).Title; got != "Why is CI slow?" {
		t.Errorf("title after the brief named it = %q", got)
	}
	if _, err := r.flow.SetBrief(r.ctx, sess.ID, briefTitled(" ")); err != nil {
		t.Fatal(err)
	}
	if got := r.task(chat.ID).Title; got != "Why is CI slow?" {
		t.Errorf("a brief with no title renamed the chat %q", got)
	}
	if _, err := r.flow.SetBrief(r.ctx, sess.ID, briefTitled(strings.Repeat("x", maxTitleLength+1))); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("a title over the limit: %v", err)
	}
	if got := r.task(chat.ID).Title; got != "Why is CI slow?" {
		t.Errorf("a refused brief renamed the chat %q", got)
	}

	if _, err := r.flow.Say(r.ctx, chat.ID, "look at the e2e job"); err != nil {
		t.Fatal(err)
	}
	pending, err := r.store.ListMessages(r.ctx, store.MessageFilter{TaskID: chat.ID, State: store.MessagePending})
	if err != nil || len(pending) != 1 || pending[0].Kind != MessageSay || pending[0].Role != store.SessionRoleMain || pending[0].Body != "look at the e2e job" {
		t.Errorf("pending = %+v, %v", pending, err)
	}
	if _, err := r.flow.Say(r.ctx, chat.ID, ""); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("empty say: %v", err)
	}
	if _, err := r.flow.Say(r.ctx, "t-nope", "hi"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("say to no task: %v", err)
	}

	queued := r.queue("ENG-1", "x")
	r.poll()
	other := r.liveSession(queued.ID)
	if _, err := r.flow.SetBrief(r.ctx, other.ID, briefTitled("renamed")); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("titling a task: %v", err)
	}
	if b, err := r.store.GetBrief(r.ctx, queued.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a refused title still wrote the task's brief: %+v, %v", b, err)
	}
}

func TestAQuickTaskIsFiledInTodoAndQueuedOnce(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "  trellis: {path: /src/trellis}\ndefault_repo: hopper\n")
	if _, err := r.flow.CreateQuickTask(r.ctx, QuickTask{Title: "x", Parent: "ENG-1"}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("without Linear: %v", err)
	}
	fake := r.withLinear()
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "Phase 1", State: "In Progress"})
	fake.AddLabel("repo:trellis")
	if _, err := r.flow.CreateQuickTask(r.ctx, QuickTask{Title: "x", Parent: "ENG-1"}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("an untracked parent: %v", err)
	}
	parent, err := r.flow.TrackParent(r.ctx, "ENG-1", "")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := r.flow.CreateQuickTask(r.ctx, QuickTask{Title: "Fix the flake", Parent: "eng-1"}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("no repo: %v", err)
	}
	if created := fake.Created(); len(created) != 0 {
		t.Fatalf("a quick task with no repo filed %v", created)
	}
	qt, err := r.flow.CreateQuickTask(r.ctx, QuickTask{Title: "Fix the flake", Text: "It fails on linux.", Parent: "eng-1", Repo: "hopper"})
	if err != nil {
		t.Fatal(err)
	}
	if qt.Kind != store.TaskKindTask || qt.Stage != store.StageQueued || qt.Ticket != "ENG-2" || qt.ParentID != parent.ID || qt.Repo != "" {
		t.Errorf("quick task = %+v", qt)
	}
	issue, _ := fake.Issue("ENG-2")
	if issue.State != "Todo" || issue.Parent != "ENG-1" || issue.Description != "It fails on linux." || len(issue.Labels) != 0 {
		t.Errorf("issue = %+v", issue)
	}
	inTrellis, err := r.flow.CreateQuickTask(r.ctx, QuickTask{Title: "Elsewhere", Parent: parent.ID, Repo: "trellis"})
	if err != nil {
		t.Fatal(err)
	}
	if issue, _ := fake.Issue(inTrellis.Ticket); inTrellis.Repo != "trellis" || !slices.Equal(issue.Labels, []string{"repo:trellis"}) {
		t.Errorf("task %+v, issue %+v", inTrellis, issue)
	}
	if _, err := r.flow.CreateQuickTask(r.ctx, QuickTask{Title: "x", Parent: "ENG-1", Repo: "nope"}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("unknown repo: %v", err)
	}

	lp, issues, err := r.flow.linear.IssueChildren(r.ctx, "ENG-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.flow.ApplyIssues(r.ctx, Seen{Parent: *parent, Linear: lp, Issues: issues}); err != nil {
		t.Fatal(err)
	}
	tasks, err := r.store.ListTasks(r.ctx, store.TaskFilter{})
	if err != nil || len(tasks) != 2 {
		t.Errorf("tasks after ingest = %+v, %v; want the two quick tasks only", tasks, err)
	}
	if got := r.task(inTrellis.ID); got.Repo != "trellis" {
		t.Errorf("ingest changed the quick task's repo: %+v", got)
	}
}

func TestPromoteFilesInProgressAndBranchesInPlace(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "default_repo: hopper\n")
	fake := r.withLinear()
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "Phase 1", State: "In Progress"})
	chat, err := r.flow.NewChat(r.ctx, "hopper")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(chat.Worktree, "notes.txt"), []byte("what the chat found\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sess := r.liveSession(chat.ID)
	written := brief.Fields{Goal: "Speed up the e2e job. It holds every merge.", Status: "Found the slow step"}
	if _, err := r.flow.SetBrief(r.ctx, sess.ID, written); err != nil {
		t.Fatal(err)
	}
	if _, err := r.flow.AddTodo(r.ctx, sess.ID, "Cache the build", ""); err != nil {
		t.Fatal(err)
	}

	for _, p := range []Promotion{
		{SessionID: sess.ID, Title: "x"},
		{SessionID: sess.ID, Title: "x", Parent: "ENG-1", Project: "abc"},
		{SessionID: sess.ID, Title: "", Parent: "ENG-1"},
		{SessionID: sess.ID, Title: "x", Parent: "not a ticket"},
		{SessionID: sess.ID, Title: "x", Parent: "ENG-1", Repo: "trellis"},
	} {
		if _, err := r.flow.Promote(r.ctx, p); !errors.Is(err, validate.ErrInvalid) {
			t.Errorf("promote %+v: %v", p, err)
		}
	}
	if created := fake.Created(); len(created) != 0 {
		t.Fatalf("refused promotions filed %v", created)
	}

	promoted, err := r.flow.Promote(r.ctx, Promotion{SessionID: sess.ID, Title: "Speed up CI", Parent: "eng-1"})
	if err != nil {
		t.Fatal(err)
	}
	if promoted.Kind != store.TaskKindTask || promoted.Stage != store.StageCoding || promoted.Ticket != "ENG-2" ||
		promoted.Title != "Speed up CI" || promoted.Branch != "eng-2-speed-up-ci" || promoted.Worktree != chat.Worktree {
		t.Errorf("promoted = %+v", promoted)
	}
	if issue, _ := fake.Issue("ENG-2"); issue.State != "In Progress" || issue.Parent != "ENG-1" || issue.NotMine {
		t.Errorf("issue = %+v", issue)
	}
	if got := r.origin.Git(chat.Worktree, "rev-parse", "--abbrev-ref", "HEAD"); got != "eng-2-speed-up-ci" {
		t.Errorf("the worktree is on %s", got)
	}
	if _, err := os.Stat(filepath.Join(chat.Worktree, "notes.txt")); err != nil {
		t.Errorf("the chat's work is gone: %v", err)
	}
	if _, err := r.store.GetChat(r.ctx, chat.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the chat row is still there: %v", err)
	}
	pending, err := r.store.ListMessages(r.ctx, store.MessageFilter{TaskID: chat.ID, State: store.MessagePending})
	if err != nil || len(pending) != 1 || pending[0].Kind != MessagePromoted || !strings.Contains(pending[0].Body, "This chat is now ENG-2") {
		t.Errorf("pending = %+v, %v", pending, err)
	}
	if b, err := r.store.GetBrief(r.ctx, chat.ID); err != nil || b.Goal != written.Goal || b.Status != written.Status ||
		!slices.Equal(b.Todo, []string{"Cache the build"}) {
		t.Errorf("the promoted task's brief = %+v, %v; want the chat's", b, err)
	}
	if a, err := r.store.GetAgent(r.ctx, chat.ID, store.SessionRoleReview); err != nil || a.Harness != "codex" {
		t.Errorf("reviewer = %+v, %v", a, err)
	}
	if _, err := r.flow.Promote(r.ctx, Promotion{TaskID: chat.ID, Title: "again", Parent: "ENG-1"}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("promoting a task: %v", err)
	}
}

func TestPromoteIntoATrackedProjectByItsTitle(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "default_repo: hopper\n")
	fake := r.withLinear()
	fake.AddProject(fakelinear.Project{ID: "proj-1", SlugID: "89204bfeef75", Name: "Infra"})
	tracked, err := r.flow.TrackParent(r.ctx, "89204bfeef75", "")
	if err != nil {
		t.Fatal(err)
	}
	chat, err := r.flow.NewChat(r.ctx, "hopper")
	if err != nil {
		t.Fatal(err)
	}
	promoted, err := r.flow.Promote(r.ctx, Promotion{TaskID: chat.ID, Title: "Infra work", Project: "infra"})
	if err != nil {
		t.Fatal(err)
	}
	if promoted.ParentID != tracked.ID {
		t.Errorf("promoted = %+v, want under %s", promoted, tracked.ID)
	}
	_, issues, err := r.flow.linear.ProjectIssues(r.ctx, "proj-1", nil)
	if err != nil || len(issues) != 1 || issues[0].Identifier != promoted.Ticket || issues[0].State != linear.InProgress {
		t.Errorf("project issues = %+v, %v", issues, err)
	}

	fake.AddProject(fakelinear.Project{ID: "proj-2", SlugID: "0c1d2e3f4a5b", Name: "Untracked"})
	another, err := r.flow.NewChat(r.ctx, "hopper")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.flow.Promote(r.ctx, Promotion{TaskID: another.ID, Title: "x", Project: "nothing-000000000000"}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("a missing project: %v", err)
	}
	promoted, err = r.flow.Promote(r.ctx, Promotion{TaskID: another.ID, Title: "Elsewhere", Project: "https://linear.app/x/project/untracked-0c1d2e3f4a5b"})
	if err != nil {
		t.Fatal(err)
	}
	if issue, _ := fake.Issue(promoted.Ticket); issue.Project != "proj-2" || promoted.ParentID != "" {
		t.Errorf("issue %+v, task %+v", issue, promoted)
	}
}

func TestAChatThatFailsToClearKeepsItsRowUntilItIsCleared(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "spare: {repo: hopper, max_age: 30m}\n")
	r.pollSpare()
	old := r.spares()[0].TaskID
	r.now = r.now.Add(31 * time.Minute)
	r.stopErr = errors.New("tmux did not answer")
	r.pollSpare()
	if got := r.task(old); got.ClosedAt.IsZero() {
		t.Fatalf("the old spare is open: %+v", got)
	}
	if _, err := r.store.GetChat(r.ctx, old); err != nil {
		t.Fatalf("the old spare's row is gone before its session stopped: %v", err)
	}
	if _, err := os.Stat(r.task(old).Worktree); err != nil {
		t.Errorf("the worktree went though the session did not stop: %v", err)
	}

	r.stopErr = nil
	r.pollSpare()
	if _, err := r.store.GetChat(r.ctx, old); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the old spare's row is still there: %v", err)
	}
	if !slices.Contains(r.stopped(), old) {
		t.Errorf("the old spare's session was not stopped: %v", r.stopped())
	}
	if _, err := os.Stat(r.task(old).Worktree); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the old spare's worktree is still there: %v", err)
	}
}

func TestClosingAChatByHandWaitsForItsRunsAndEndsPromotion(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "default_repo: hopper\n")
	fake := r.withLinear()
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "Phase 1", State: "In Progress"})
	chat, err := r.flow.NewChat(r.ctx, "hopper")
	if err != nil {
		t.Fatal(err)
	}
	sess := r.liveSession(chat.ID)
	raised, err := r.flow.RaiseRun(r.ctx, sess.ID, run.Request{
		Site:    run.SiteLaptop,
		Summary: "List the staging clusters",
		Steps:   []run.Step{{Title: "List the clusters", Tool: run.ToolAWS, Target: run.Target{Profile: "staging", Region: "us-west-2"}, Args: run.Args{"eks", "list-clusters"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if why, err := r.flow.CloseBlocked(r.ctx, *r.task(chat.ID)); err != nil || !strings.Contains(why, raised.ID) {
		t.Errorf("close blocked = %q, %v; want the run", why, err)
	}
	if _, err := r.flow.CloseChat(r.ctx, chat.ID, WorktreeChoice{}); !errors.Is(err, validate.ErrInvalid) {
		t.Fatalf("closing a chat with a run not finished: %v", err)
	}
	if got := r.task(chat.ID); !got.ClosedAt.IsZero() || slices.Contains(r.stopped(), chat.ID) {
		t.Fatalf("a refused close closed the chat: %+v, stopped %v", got, r.stopped())
	}
	steps, err := r.store.ListRuns(r.ctx, raised.ID)
	if err != nil || len(steps) != 1 {
		t.Fatalf("steps = %+v, %v", steps, err)
	}
	if _, err := r.flow.ReportRunStep(r.ctx, steps[0].ID, StepReport{State: store.RunDenied, Summary: "not now"}); err != nil {
		t.Fatal(err)
	}

	r.stopErr = errors.New("tmux did not answer")
	if _, err := r.flow.CloseChat(r.ctx, chat.ID, WorktreeChoice{}); err == nil {
		t.Fatal("the close reported success though the session did not stop")
	}
	if _, err := r.flow.Promote(r.ctx, Promotion{TaskID: chat.ID, Title: "x", Parent: "ENG-1"}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("promoting a chat being closed: %v", err)
	}
	if created := fake.Created(); len(created) != 0 {
		t.Errorf("promoting a closed chat filed %v", created)
	}

	r.stopErr = nil
	closed, err := r.flow.CloseChat(r.ctx, chat.ID, WorktreeChoice{})
	if err == nil {
		t.Fatalf("closing a closed chat again: %+v", closed)
	}
	r.pollSpare()
	if _, err := r.store.GetChat(r.ctx, chat.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the chat row is still there: %v", err)
	}
	if _, err := os.Stat(chat.Worktree); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the worktree is still there: %v", err)
	}
}

func TestClosingAChatWithUnpushedWorkKeepsOrDiscardsIt(t *testing.T) {
	t.Parallel()
	for _, choice := range []WorktreeChoice{{KeepWorktree: true}, {Discard: true}} {
		t.Run(choiceName(choice), func(t *testing.T) {
			r := newChatRig(t, "default_repo: hopper\n")
			chat, err := r.flow.NewChat(r.ctx, "hopper")
			if err != nil {
				t.Fatal(err)
			}
			r.liveSession(chat.ID)
			if err := os.WriteFile(filepath.Join(chat.Worktree, "work.txt"), []byte("x\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if got, err := r.flow.Unpushed(r.ctx, chat.ID); err != nil || got != "1 uncommitted change" {
				t.Errorf("unpushed = %q, %v", got, err)
			}
			_, err = r.flow.CloseChat(r.ctx, chat.ID, WorktreeChoice{})
			if !errors.Is(err, validate.ErrInvalid) || !strings.Contains(err.Error(), "1 uncommitted change") ||
				!strings.Contains(err.Error(), "--discard") || !strings.Contains(err.Error(), "--keep-worktree") {
				t.Fatalf("close = %v, want a refusal naming the work, --discard and --keep-worktree", err)
			}
			if got := r.task(chat.ID); !got.ClosedAt.IsZero() || slices.Contains(r.stopped(), chat.ID) {
				t.Fatalf("a refused close closed the chat: %+v, stopped %v", got, r.stopped())
			}

			closed, err := r.flow.CloseChat(r.ctx, chat.ID, choice)
			if err != nil || closed.ClosedAt.IsZero() || !slices.Contains(r.stopped(), chat.ID) {
				t.Fatalf("close = %+v, %v, stopped %v", closed, err, r.stopped())
			}
			r.pollSpare()
			if _, err := r.store.GetChat(r.ctx, chat.ID); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("the chat row is still there: %v", err)
			}
			_, statErr := os.Stat(filepath.Join(chat.Worktree, "work.txt"))
			if choice.KeepWorktree && statErr != nil {
				t.Errorf("keeping the worktree lost the work: %v", statErr)
			}
			if choice.Discard && !errors.Is(statErr, os.ErrNotExist) {
				t.Errorf("discarding left the worktree: %v", statErr)
			}
		})
	}
}

func TestAChatClosedKeepingItsWorktreeKeepsItWhenTheSpareLoopFinishesTheClose(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "default_repo: hopper\n")
	chat, err := r.flow.NewChat(r.ctx, "hopper")
	if err != nil {
		t.Fatal(err)
	}
	r.liveSession(chat.ID)
	if err := os.WriteFile(filepath.Join(chat.Worktree, "work.txt"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.stopErr = errors.New("tmux did not answer")
	if _, err := r.flow.CloseChat(r.ctx, chat.ID, WorktreeChoice{KeepWorktree: true}); err == nil {
		t.Fatal("the close reported success though the session did not stop")
	}
	if c, err := r.store.GetChat(r.ctx, chat.ID); err != nil || !c.KeepWorktree {
		t.Fatalf("chat row = %+v, %v; want it kept, marked keep_worktree", c, err)
	}
	r.stopErr = nil
	r.pollSpare()
	if _, err := r.store.GetChat(r.ctx, chat.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the chat row is still there: %v", err)
	}
	if !slices.Contains(r.stopped(), chat.ID) {
		t.Errorf("the session was not stopped: %v", r.stopped())
	}
	if _, err := os.Stat(filepath.Join(chat.Worktree, "work.txt")); err != nil {
		t.Errorf("the spare loop removed a kept worktree: %v", err)
	}
}

func TestRecoverChatsDropsOnlyChatsAStoppedDaemonWasStarting(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "default_repo: hopper\n")
	started, err := r.flow.NewChat(r.ctx, "hopper")
	if err != nil {
		t.Fatal(err)
	}
	cut, _, err := r.store.CreateChat(r.ctx, store.Task{Title: chatTitle, Repo: "hopper"}, false)
	if err != nil {
		t.Fatal(err)
	}
	// A daemon starts, and a chat is being started for Ben as it recovers.
	r.restart()
	r.flow.started = time.Now().Truncate(time.Microsecond)
	fresh, _, err := r.store.CreateChat(r.ctx, store.Task{Title: chatTitle, Repo: "hopper"}, false)
	if err != nil {
		t.Fatal(err)
	}

	if err := r.flow.RecoverChats(r.ctx); err != nil {
		t.Fatal(err)
	}
	if got := r.task(cut.ID); got.ClosedAt.IsZero() {
		t.Errorf("the chat cut off mid-start is open: %+v", got)
	}
	if _, err := r.store.GetChat(r.ctx, cut.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("its row is still there: %v", err)
	}
	for _, id := range []string{started.ID, fresh.ID} {
		if got := r.task(id); !got.ClosedAt.IsZero() {
			t.Errorf("chat %s was dropped: %+v", id, got)
		}
	}
}

func TestConcurrentPromotionsFileOneIssue(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "default_repo: hopper\n")
	fake := r.withLinear()
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "Phase 1", State: "In Progress"})
	chat, err := r.flow.NewChat(r.ctx, "hopper")
	if err != nil {
		t.Fatal(err)
	}
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		wins []*store.Task
	)
	for _, title := range []string{"First", "Second"} {
		wg.Go(func() {
			got, err := r.flow.Promote(r.ctx, Promotion{TaskID: chat.ID, Title: title, Parent: "ENG-1"})
			if err != nil {
				if !errors.Is(err, validate.ErrInvalid) {
					t.Errorf("the losing promotion: %v", err)
				}
				return
			}
			mu.Lock()
			wins = append(wins, got)
			mu.Unlock()
		})
	}
	wg.Wait()
	if len(wins) != 1 {
		t.Fatalf("%d promotions won, want 1", len(wins))
	}
	if created := fake.Created(); len(created) != 1 {
		t.Errorf("filed %v, want one issue", created)
	}
	if got := r.origin.Git(chat.Worktree, "rev-parse", "--abbrev-ref", "HEAD"); got != wins[0].Branch {
		t.Errorf("the worktree is on %s, the task on %s", got, wins[0].Branch)
	}
}

// TestAChatIsTitledFromBensFirstMessageUntilItsAgentNamesIt: "New chat"
// takes the first line of Ben's first message; a later message leaves it,
// and the agent's title replaces it.
func TestAChatIsTitledFromBensFirstMessageUntilItsAgentNamesIt(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "default_repo: hopper\n")
	chat, err := r.flow.NewChat(r.ctx, "hopper")
	if err != nil {
		t.Fatal(err)
	}
	if chat.Title != "New chat" {
		t.Fatalf("a new chat is titled %q", chat.Title)
	}
	first := "  Why is   the e2e job slow?\nIt timed out twice today."
	if _, err := r.flow.Say(r.ctx, chat.ID, first); err != nil {
		t.Fatal(err)
	}
	if got := r.task(chat.ID).Title; got != "Why is the e2e job slow?" {
		t.Errorf("title after the first message = %q, want its first line", got)
	}
	if _, err := r.flow.Say(r.ctx, chat.ID, "and the unit job?"); err != nil {
		t.Fatal(err)
	}
	if got := r.task(chat.ID).Title; got != "Why is the e2e job slow?" {
		t.Errorf("a second message retitled the chat %q", got)
	}
	if _, err := r.flow.SetBrief(r.ctx, r.liveSession(chat.ID).ID, briefTitled("Speed up the e2e job")); err != nil {
		t.Fatal(err)
	}
	if got := r.task(chat.ID).Title; got != "Speed up the e2e job" {
		t.Errorf("title after the agent named it = %q", got)
	}

	long := strings.Repeat("word ", 40)
	if got := titleFrom(long); len([]rune(got)) != maxSaidTitle || !strings.HasSuffix(got, "…") {
		t.Errorf("titleFrom(40 words) = %q, want %d characters ending in …", got, maxSaidTitle)
	}
}

// TestAChatsConversationIsBensMessagesAndTheAgentsReplies: a chat agent's
// turn end keeps its reply; Ben's messages are in the order the agent took
// them, queued ones last; a task's turns and empty replies are not kept.
func TestAChatsConversationIsBensMessagesAndTheAgentsReplies(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "default_repo: hopper\n")
	chat, err := r.flow.NewChat(r.ctx, "hopper")
	if err != nil {
		t.Fatal(err)
	}
	sess := r.liveSession(chat.ID)
	for _, text := range []string{"Why is the e2e job slow?", "and the unit job?"} {
		if _, err := r.flow.Say(r.ctx, chat.ID, text); err != nil {
			t.Fatal(err)
		}
	}
	pending, err := r.store.ListMessages(r.ctx, store.MessageFilter{TaskID: chat.ID, State: store.MessagePending})
	if err != nil || len(pending) != 2 {
		t.Fatalf("pending = %+v, %v", pending, err)
	}
	deliver := func(id string) {
		t.Helper()
		if _, err := r.store.UpdateMessage(r.ctx, id, store.EventMessageDelivered, func(m *store.Message) error {
			m.State, m.DeliveredAt = store.MessageDelivered, time.Now()
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	shown := func() string {
		t.Helper()
		said, err := r.flow.Conversation(r.ctx, chat.ID)
		if err != nil {
			t.Fatal(err)
		}
		var lines []string
		for _, s := range said {
			lines = append(lines, fmt.Sprintf("%s:%s:%t", s.By, s.Body, s.Queued))
		}
		return strings.Join(lines, " | ")
	}

	deliver(pending[0].ID)
	reply := func(text string) func() (string, error) { return func() (string, error) { return text, nil } }
	if err := r.flow.KeepReply(r.ctx, sess.ID, reply("  Each test waits 10s for tmux.  ")); err != nil {
		t.Fatal(err)
	}
	if err := r.flow.KeepReply(r.ctx, sess.ID, reply("   ")); err != nil {
		t.Fatal(err)
	}
	want := "ben:Why is the e2e job slow?:false | agent:Each test waits 10s for tmux.:false | ben:and the unit job?:true"
	if got := shown(); got != want {
		t.Errorf("mid-turn conversation =\n%s\nwant\n%s", got, want)
	}
	deliver(pending[1].ID)
	for _, m := range []store.Message{
		{TaskID: chat.ID, Role: store.SessionRoleMain, Kind: MessageSend, Body: "from the CLI", State: store.MessageDelivered},
		{TaskID: chat.ID, Role: store.SessionRoleMain, Kind: MessageSend, Body: "withdrawn", State: store.MessageFailed},
		{TaskID: chat.ID, Role: store.SessionRoleMain, Kind: "kickoff", Body: "hopper's own", State: store.MessageDelivered},
	} {
		var created *store.Message
		if err := r.store.InTx(r.ctx, func(tx store.Tx) (err error) { created, err = tx.CreateMessage(r.ctx, m); return err }); err != nil {
			t.Fatal(err)
		}
		if m.State == store.MessageDelivered {
			deliver(created.ID)
			continue
		}
		if _, err := r.store.UpdateMessage(r.ctx, created.ID, store.EventMessageSendFailed, func(f *store.Message) error {
			f.State = store.MessageFailed
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	want = "ben:Why is the e2e job slow?:false | agent:Each test waits 10s for tmux.:false | ben:and the unit job?:false | ben:from the CLI:false"
	if got := shown(); got != want {
		t.Errorf("conversation once the agent took the second message =\n%s\nwant\n%s", got, want)
	}

	task := r.queue("ENG-1", "x")
	r.poll()
	called := false
	if err := r.flow.KeepReply(r.ctx, r.liveSession(task.ID).ID, func() (string, error) { called = true; return "done", nil }); err != nil {
		t.Fatal(err)
	}
	if replies, err := r.store.ListReplies(r.ctx, task.ID); err != nil || len(replies) != 0 || called {
		t.Errorf("a task's turn kept %+v (read=%v), %v; want nothing read or kept", replies, called, err)
	}
}

func TestEachSpareRepoKeepsOneSpareAndNewChatClaimsItsRepos(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "")
	cfg, err := config.Parse([]byte(fmt.Sprintf("worktrees_dir: %s\ndefault_repo: hopper\nrepos:\n  hopper: {path: %[2]s}\n  other: {path: %[2]s}\n"+
		"spare: {repo: hopper, repos: [other, hopper]}\n", r.worktrees, r.origin.Clone)))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"hopper", "other"}; !slices.Equal(cfg.Spare.Repos, want) {
		t.Fatalf("spare repos = %v, want %v", cfg.Spare.Repos, want)
	}
	r.flow = New(r.deps(cfg))
	if got, want := r.flow.ChatRepos(), []ChatRepo{{"hopper", true, true}, {"other", false, true}}; !slices.Equal(got, want) {
		t.Errorf("chat repos = %+v, want %+v", got, want)
	}

	r.pollSpare()
	r.pollSpare()
	byRepo := map[string]string{}
	for _, c := range r.spares() {
		if byRepo[c.Repo] != "" {
			t.Fatalf("two spares of %s: %+v", c.Repo, r.spares())
		}
		byRepo[c.Repo] = c.TaskID
	}
	if len(byRepo) != 2 || len(r.started) != 2 {
		t.Fatalf("spares = %v, started %v; want one of hopper and one of other", byRepo, r.started)
	}

	claimed, err := r.flow.NewChat(r.ctx, "other")
	if err != nil {
		t.Fatal(err)
	}
	if claimed.ID != byRepo["other"] || claimed.Repo != "other" {
		t.Errorf("new chat of other = %s (%s), want the spare %s", claimed.ID, claimed.Repo, byRepo["other"])
	}
	r.pollSpare()
	after := map[string]string{}
	for _, c := range r.spares() {
		after[c.Repo] = c.TaskID
	}
	if after["hopper"] != byRepo["hopper"] || after["other"] == "" || after["other"] == byRepo["other"] {
		t.Errorf("spares after the claim = %v; want hopper's kept and a new one of other", after)
	}
}
