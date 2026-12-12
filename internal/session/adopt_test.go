package session

import (
	"context"
	"strings"
	"testing"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/tmux"
)

func (f *recordingRunner) Find(context.Context, string) (Ref, bool, error) { return Ref{}, false, nil }

func TestAdoptARecordedSessionIsANoOp(t *testing.T) {
	ctx := context.Background()
	svc, runner, sess := newTestService(t)
	adopted, err := svc.Adopt(ctx, sess.ID)
	if err != nil || !adopted {
		t.Fatalf("adopt a launched session: %v %v", adopted, err)
	}
	if len(runner.watched) != 0 {
		t.Errorf("watched %v again", runner.watched)
	}
}

// unrecorded makes a session row as StartForTask does before it launches
// tmux, which is where a daemon stopped mid-start leaves it.
func (r *rig) unrecorded(t *testing.T) *store.Session {
	t.Helper()
	sess, err := r.store.CreateSession(context.Background(), store.Session{TaskID: r.task.ID, Role: store.SessionRoleMain, Harness: "fake"})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	return sess
}

func TestAdoptASessionLaunchedBeforeARestart(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	sess := r.unrecorded(t)
	if err := r.tmux.NewSession(ctx, tmux.Session{Name: sess.ID, Dir: t.TempDir(), Command: []string{"sleep", "60"}}); err != nil {
		t.Fatalf("start the orphaned tmux session: %v", err)
	}

	adopted, err := r.svc.Adopt(ctx, sess.ID)
	if err != nil || !adopted {
		t.Fatalf("adopt: %v %v", adopted, err)
	}
	if got := r.session(t, sess.ID); got.TmuxName != sess.ID || got.Ended() {
		t.Fatalf("adopted session: %+v", got)
	}

	// Watched: when its tmux session goes, the session is recorded as ended.
	if _, err := r.tmux.Run(ctx, nil, "kill-session", "-t", "="+sess.ID); err != nil {
		t.Fatalf("kill: %v", err)
	}
	waitUntil(t, "the adopted session is recorded as ended", func() bool { return r.session(t, sess.ID).Ended() })
}

func TestAdoptEndsASessionThatNeverLaunched(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	sess := r.unrecorded(t)
	adopted, err := r.svc.Adopt(ctx, sess.ID)
	if err != nil || adopted {
		t.Fatalf("adopt: %v %v", adopted, err)
	}
	if got := r.session(t, sess.ID); !got.Ended() || got.TmuxName != "" {
		t.Errorf("session: %+v", got)
	}
}

func TestFindMatchesTheNameStartSessionUses(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	sess, err := r.svc.StartForTask(ctx, r.task.ID)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	ref, found, err := r.runner.Find(ctx, sess.ID)
	if err != nil || !found || ref.TmuxName != sess.TmuxName {
		t.Errorf("find %s: %+v %v %v; recorded tmux name %q", sess.ID, ref, found, err, sess.TmuxName)
	}
	if _, found, err := r.runner.Find(ctx, "s-nope"); err != nil || found {
		t.Errorf("find a session that does not exist: %v %v", found, err)
	}
}

// racingRunner finds every session running in tmux, and runs during while it
// looks, as another adopter would between Adopt's read and its write.
type racingRunner struct {
	*recordingRunner
	during func()
}

func (f *racingRunner) Find(_ context.Context, id string) (Ref, bool, error) {
	f.during()
	return Ref{ID: id, TmuxName: id}, true, nil
}

// TestAdoptRecordsALaunchOnce: two adopters of one session both find it in
// tmux; only the first records the launch and watches it.
func TestAdoptRecordsALaunchOnce(t *testing.T) {
	ctx := context.Background()
	svc, _, first := newTestService(t)
	runner := &racingRunner{recordingRunner: &recordingRunner{events: make(chan Event)}}
	svc.runner = runner
	sess, err := svc.store.CreateSession(ctx, store.Session{TaskID: first.TaskID, Role: store.SessionRoleMain, Harness: "fake"})
	if err != nil {
		t.Fatal(err)
	}
	runner.during = func() {
		runner.during = func() {}
		if adopted, err := svc.Adopt(ctx, sess.ID); err != nil || !adopted {
			t.Errorf("the other adopter: %v %v", adopted, err)
		}
	}

	if adopted, err := svc.Adopt(ctx, sess.ID); err != nil || !adopted {
		t.Fatalf("adopt: %v %v", adopted, err)
	}
	if len(runner.watched) != 1 {
		t.Errorf("watched %v, want the session once", runner.watched)
	}
	events, err := svc.store.EventsAfter(ctx, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	launches := 0
	for _, e := range events {
		if e.Type == store.EventSessionLaunched && strings.Contains(string(e.Payload), sess.ID) {
			launches++
		}
	}
	if launches != 1 {
		t.Errorf("%d launch events for %s, want 1", launches, sess.ID)
	}
}
