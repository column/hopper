package workflow

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/pr"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
)

func (r *prRig) errorCards() []request.Problem {
	r.t.Helper()
	var out []request.Problem
	for _, q := range r.open() {
		if q.Type == store.RequestProblem {
			out = append(out, payloadOf[request.Problem](r.t, q))
		}
	}
	return out
}

func (r *prRig) failLook(msg string) {
	r.t.Helper()
	if err := r.flow.GitHubFailed(r.ctx, r.task.ID, errors.New(msg)); err != nil {
		r.t.Fatal(err)
	}
}

func TestAFailingLookAtGitHubReachesBenOnce(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	r.apply(openPR(nil))
	const forbidden = "look at the PR: github graphql: Resource not accessible by personal access token"

	r.failLook(forbidden)
	r.failLook(forbidden)
	cards := r.errorCards()
	if len(cards) != 1 || !strings.Contains(cards[0].Problem, "can't read PR #7 on GitHub: the token lacks a permission") ||
		cards[0].Detail != forbidden || !strings.Contains(cards[0].Fix, "Actions") {
		t.Fatalf("error cards = %+v, want one naming the permissions", cards)
	}
	r.now = r.now.Add(time.Minute)
	r.failLook("look at the PR: something else")
	if v := r.view(r.task.ID); v.Reason != "hopper can't read PR #7 on GitHub: the token lacks a permission" {
		t.Errorf("reason with the card open = %q", v.Reason)
	}

	card := r.only(store.RequestProblem)
	if err := r.answer(card.ID, request.Answer{Option: 1}); err != nil {
		t.Fatal(err)
	}
	r.failLook(forbidden)
	if cards := r.errorCards(); len(cards) != 0 {
		t.Errorf("a dismissed card came back while GitHub still fails: %+v", cards)
	}
	if v := r.view(r.task.ID); v.State != "waiting" || v.Reason != "Waiting on GitHub: look at the PR: github graphql: Resource not accessible by personal access token" {
		t.Errorf("view = %s %q, want waiting on GitHub", v.State, v.Reason)
	}

	r.now = r.now.Add(time.Minute)
	r.apply(openPR(nil))
	if v := r.view(r.task.ID); strings.Contains(v.Reason, "GitHub") {
		t.Errorf("reason after a good look = %q", v.Reason)
	}
	r.now = r.now.Add(time.Minute)
	r.failLook(forbidden)
	if cards := r.errorCards(); len(cards) != 1 {
		t.Errorf("a new failure after a good look: %+v, want the card again", cards)
	}
	r.now = r.now.Add(time.Minute)
	r.apply(openPR(nil))
	if cards := r.errorCards(); len(cards) != 0 {
		t.Errorf("a good look left %+v open", cards)
	}
}

func TestAPartGitHubRefusesGetsACardUntilItIsReadable(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	teams := pr.Unreadable{Part: pr.PartTeams, Grant: "Organization permissions: Members (read)", Err: "Resource not accessible by personal access token"}
	refused := func(s *pr.Status) { s.Requested, s.Unreadable = []string{pr.UnreadableTeam}, []pr.Unreadable{teams} }

	r.apply(openPR(refused))
	r.apply(openPR(refused))
	cards := r.errorCards()
	if len(cards) != 1 || cards[0].Problem != "hopper can't see which team is asked to review PR #7" || !strings.Contains(cards[0].Fix, "Members (read)") {
		t.Fatalf("error cards = %+v", cards)
	}
	if got := r.waits(); len(got) != 2 || got[1] != "reviewers:7" {
		t.Errorf("waits = %v", got)
	}
	p, err := r.store.GetPR(r.ctx, r.task.ID)
	if err != nil || len(p.Reviewers) != 1 || p.Reviewers[0] != pr.UnreadableTeam {
		t.Errorf("pr = %+v, %v; want the unreadable team kept as asked", p, err)
	}

	r.apply(openPR(func(s *pr.Status) { s.Requested = []string{"column/eng"} }))
	if cards := r.errorCards(); len(cards) != 0 {
		t.Errorf("readable again, still open: %+v", cards)
	}
}

func TestUnknownCIIsNeverTakenAsPassing(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	checks := pr.Unreadable{Part: pr.PartChecks, Grant: "Repository permissions: Actions (read)", Err: "HTTP 403"}
	r.apply(openPR(func(s *pr.Status) {
		s.CI, s.MergeState, s.ReviewDecision, s.Unreadable = pr.CIUnknown, "CLEAN", "APPROVED", []pr.Unreadable{checks}
	}))
	for _, q := range r.open() {
		if q.Type == store.RequestMerge && payloadOf[request.Merge](t, q).CI != "unknown" {
			t.Errorf("merge card CI = %q, want unknown", payloadOf[request.Merge](t, q).CI)
		}
	}
	if cards := r.errorCards(); len(cards) != 1 || !strings.Contains(cards[0].Problem, "checks of PR #7") ||
		!strings.Contains(cards[0].Fix, "github.app_id") {
		t.Errorf("error cards = %+v", cards)
	}
}

func TestADismissedCardsRecoveryOutlivesARestart(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	r.apply(openPR(nil))
	const forbidden = "look at the PR: github graphql: Resource not accessible by personal access token"
	r.failLook(forbidden)
	card := r.only(store.RequestProblem)
	if err := r.answer(card.ID, request.Answer{Option: 1}); err != nil {
		t.Fatal(err)
	}
	seq, err := r.store.LastEventSeq(r.ctx)
	if err != nil {
		t.Fatal(err)
	}

	r.now = r.now.Add(time.Minute)
	r.apply(openPR(nil))
	events, err := r.store.EventsAfter(r.ctx, seq, 100)
	if err != nil {
		t.Fatal(err)
	}
	updated := false
	for _, e := range events {
		updated = updated || e.Type == store.EventRequestUpdated && strings.Contains(string(e.Payload), card.ID)
	}
	if !updated {
		t.Errorf("events after the recovery = %+v, want the dismissed card updated so the page sees it", events)
	}
	if v := r.view(r.task.ID); strings.Contains(v.Reason, "GitHub") {
		t.Errorf("reason after a good look = %q", v.Reason)
	}

	r.flow.github = map[string]githubProblem{}
	r.now = r.now.Add(time.Minute)
	r.failLook(forbidden)
	if cards := r.errorCards(); len(cards) != 1 {
		t.Errorf("a failure after the recovery and a restart: %+v, want a new card", cards)
	}
}

func TestGitHubCardsNameTheAppWhenOneReads(t *testing.T) {
	app := config.GitHubApp{ID: 6145536, Key: "/home/ben/.config/hopper/github-app.pem", Org: "column"}
	for _, tt := range []struct {
		name string
		card request.Problem
		want string
	}{
		{"refused credentials", failedCard(7, "Bad credentials (HTTP 401)", app), "/home/ben/.config/hopper/github-app.pem is GitHub App 6145536's"},
		{"a missing permission", failedCard(7, "Resource not accessible by integration (HTTP 403)", app), "Give the GitHub App 6145536 read access"},
		{"teams", unreadableCard(7, pr.Unreadable{Part: pr.PartTeams}, app), "Grant GitHub App 6145536 Organization permissions: Members"},
		{"checks", unreadableCard(7, pr.Unreadable{Part: pr.PartChecks}, app), "Grant GitHub App 6145536 Repository permissions: Checks"},
	} {
		if !strings.Contains(tt.card.Fix, tt.want) || strings.Contains(tt.card.Fix, "gh auth login") || strings.Contains(tt.card.Fix, "token gh uses") {
			t.Errorf("%s: fix = %q, want %q", tt.name, tt.card.Fix, tt.want)
		}
	}
	if c := failedCard(7, "Bad credentials (HTTP 401)", config.GitHubApp{}); !strings.Contains(c.Fix, "gh auth login") {
		t.Errorf("without an App, refused credentials: %q", c.Fix)
	}
}

func TestAFailingLookAtGitHubHidesAWaitTimerToo(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	r.apply(openPR(nil))
	if _, err := r.store.CreateTimer(r.ctx, store.Timer{OwnerKind: store.TimerOwnerTask, OwnerID: r.task.ID, Kind: store.TimerWait, DueAt: r.now.Add(time.Hour), Reason: "check CI again"}); err != nil {
		t.Fatal(err)
	}
	if v := r.view(r.task.ID); !strings.Contains(v.Reason, "(+1 more)") {
		t.Fatalf("reason with a wait = %q", v.Reason)
	}
	const forbidden = "look at the PR: github graphql: Resource not accessible by personal access token"
	r.failLook(forbidden)
	if err := r.answer(r.only(store.RequestProblem).ID, request.Answer{Option: 1}); err != nil {
		t.Fatal(err)
	}
	r.failLook(forbidden)
	if v := r.view(r.task.ID); v.State != "waiting" || v.Reason != "Waiting on GitHub: "+forbidden {
		t.Errorf("view = %s %q, want waiting on GitHub alone", v.State, v.Reason)
	}
}
