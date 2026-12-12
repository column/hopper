package workflow

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
)

func TestEveryPlansTicketsSkipEveryCheckpointAndStandaloneTasksKeepTheConfigs(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	child, _ := l.child(0, store.StageCoding)
	want := task.Settings{AgentReview: true}
	for _, auto := range []bool{false, true} {
		l.setAuto(auto)
		got, err := l.flow.Settings(l.ctx, child.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("with auto %v the plan's ticket has %+v; want the agent review and no checkpoint", auto, got)
		}
	}
	if _, err := l.flow.SetSetting(l.ctx, SettingChange{TaskID: child.ID, Setting: task.SettingBeforeMerge, On: true}); err != nil {
		t.Fatal(err)
	}
	if got, err := l.flow.Settings(l.ctx, child.ID); err != nil || !got.BeforeMerge || got.BeforePR {
		t.Fatalf("Ben turned before_merge on for the ticket, yet it has %+v (%v)", got, err)
	}

	standalone, err := l.store.CreateTask(l.ctx, store.Task{Ticket: "ENG-900", Title: "Alone", Stage: store.StageCoding, Repo: "hopper"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := l.flow.Settings(l.ctx, standalone.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got != l.flow.defaultSettings() || !got.BeforePR {
		t.Fatalf("a standalone task has %+v; want the config's %+v", got, l.flow.defaultSettings())
	}
}

func TestHopperAnswersAnAutoPlansCardsForBenAfterAMinute(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	child, sess := l.child(0, store.StageCoding)
	asked, err := l.flow.Ask(l.ctx, sess.ID, request.Question{Text: "Which channel?", Options: []string{"#security (recommended)", "A new one"}})
	if err != nil {
		t.Fatal(err)
	}
	runReq, err := l.flow.RaiseRun(l.ctx, sess.ID, readOnlyRun())
	if err != nil {
		t.Fatal(err)
	}

	l.now = time.Now().Add(2 * time.Minute)
	if err := l.flow.autoAnswer(l.ctx); err != nil {
		t.Fatal(err)
	}
	if got := l.request(asked.ID); got.State != store.RequestOpen {
		t.Fatalf("with auto mode off the question is %s; it waits for Ben", got.State)
	}

	l.setAuto(true)
	l.now = time.Now()
	if err := l.flow.autoAnswer(l.ctx); err != nil {
		t.Fatal(err)
	}
	if got := l.request(asked.ID); got.State != store.RequestOpen {
		t.Fatalf("a question under a minute old is %s; Ben gets a minute to see it", got.State)
	}

	l.now = time.Now().Add(2 * time.Minute)
	l.sent = nil
	if err := l.flow.autoAnswer(l.ctx); err != nil {
		t.Fatal(err)
	}
	got := l.request(asked.ID)
	var a request.Answer
	if err := json.Unmarshal(got.Answer, &a); err != nil {
		t.Fatal(err)
	}
	if got.State != store.RequestAnswered || a.Option != 1 || a.By != AnswerByAuto {
		t.Fatalf("the question is %s with %+v; want option 1, answered by %s", got.State, a, AnswerByAuto)
	}
	if len(l.sent) != 1 || !strings.Contains(l.sent[0], "auto mode, so hopper answered the card "+asked.ID) || !strings.Contains(l.sent[0], "#security (recommended)") {
		t.Fatalf("the coder of %s was told %q", child.ID, l.sent)
	}
	if got := l.request(runReq.ID); got.State != store.RequestOpen {
		t.Fatalf("the run is %s; a run always waits for Ben", got.State)
	}
}

func TestHopperLeavesAnAutoPlansRevisionThatChangesADecisionToBen(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	l.setAuto(true)
	rv := request.Review{Summary: "Changes D-2", Stage: request.StageRevision}
	if a, ok, err := l.flow.autoAnswerFor(l.ctx, l.storedRequest(store.RequestReview, &rv)); err != nil || ok {
		t.Fatalf("hopper would answer a revision with %+v (%v)", a, err)
	}
	slicing := request.Review{Summary: "Plan doc", Stage: request.StageSlicing}
	if a, ok, err := l.flow.autoAnswerFor(l.ctx, l.storedRequest(store.RequestReview, &slicing)); err != nil || !ok || a.Option != 1 {
		t.Fatalf("hopper answers the slicing gate with %+v, %v (%v); want option 1", a, ok, err)
	}
}

func TestHopperSendsAnAutoPlansFailedFilingBackToItsAgent(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	l.setAuto(true)
	q := request.Question{Text: "Filing failed: linear does not match the plan", Options: []string{"File again", "Back to slicing"}, Action: request.ActionPlanFiling}
	r := l.storedRequest(store.RequestQuestion, &q)
	r.RaisedBy = store.RaisedByDaemon
	if a, ok, err := l.flow.autoAnswerFor(l.ctx, r); err != nil || !ok || a.Option != optionBackToSlicing {
		t.Fatalf("hopper answers a failed filing with %+v, %v (%v); filing the same file again fails the same way, so the agent fixes it", a, ok, err)
	}
}

func (l *livingPlan) request(id string) *store.Request {
	l.t.Helper()
	r, err := l.store.GetRequest(l.ctx, id)
	if err != nil {
		l.t.Fatal(err)
	}
	return r
}

func (l *livingPlan) storedRequest(typ store.RequestType, shape request.Shape) store.Request {
	l.t.Helper()
	payload, err := json.Marshal(shape)
	if err != nil {
		l.t.Fatal(err)
	}
	return store.Request{TaskID: l.plan.ID, Type: typ, Payload: payload, RaisedBy: store.RaisedByAgent}
}

func readOnlyRun() run.Request {
	return run.Request{
		Summary: "Read the WAF",
		Site:    run.SiteLaptop,
		Steps:   []run.Step{{Title: "List the web ACLs", Tool: run.ToolAWS, Target: run.Target{Profile: "staging", Region: "us-west-2"}, Args: []string{"wafv2", "list-web-acls", "--scope", "REGIONAL"}}},
	}
}

func TestHopperStopsAnsweringATasksCardsThatComeBackEveryTurn(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	_, sess := l.child(0, store.StageCoding)
	l.setAuto(true)
	var last *store.Request
	for i := range maxAutoAnswers + 1 {
		asked, err := l.flow.Ask(l.ctx, sess.ID, request.Question{Text: "Again?", Options: []string{"Yes", "No"}})
		if err != nil {
			t.Fatal(err)
		}
		l.now = time.Now().Add(time.Duration(i+2) * time.Minute)
		if err := l.flow.autoAnswer(l.ctx); err != nil {
			t.Fatal(err)
		}
		last = l.request(asked.ID)
		if i < maxAutoAnswers && last.State != store.RequestAnswered {
			t.Fatalf("card %d is %s; hopper answers the first %d", i+1, last.State, maxAutoAnswers)
		}
	}
	if last.State != store.RequestOpen {
		t.Fatalf("card %d is %s; past %d answers in %s the task's cards wait for Ben", maxAutoAnswers+1, last.State, maxAutoAnswers, autoAnswerWindow)
	}
}

func TestARunOfAPlansTicketCarriesThePlanAndAnAutoApprovalAnswersItByAuto(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	_, sess := l.child(0, store.StageCoding)
	l.setAuto(true)
	raised, err := l.flow.RaiseRun(l.ctx, sess.ID, readOnlyRun())
	if err != nil {
		t.Fatal(err)
	}
	standalone, err := l.store.CreateTask(l.ctx, store.Task{Ticket: "ENG-901", Title: "Alone", Stage: store.StageCoding, Repo: "hopper"})
	if err != nil {
		t.Fatal(err)
	}
	alone, err := l.store.PlanOfTicket(l.ctx, standalone.ID)
	if err != nil || alone != (store.TaskPlan{}) {
		t.Fatalf("a standalone task's plan = %+v, %v; want none", alone, err)
	}
	ownPlan, err := l.store.PlanOfTicket(l.ctx, l.plan.ID)
	if err != nil || ownPlan != (store.TaskPlan{}) {
		t.Fatalf("the plan's own task's plan = %+v, %v; want none: it is not one of its tickets", ownPlan, err)
	}

	runs, err := l.flow.UnfinishedRuns(l.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].PlanID != l.plan.ID || runs[0].PlanStage != store.StageImplementing || !runs[0].PlanAuto {
		t.Fatalf("unfinished runs = %+v; want %s carrying plan %s, implementing, auto", runs, raised.ID, l.plan.ID)
	}

	steps, err := l.store.ListRuns(l.ctx, raised.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.flow.ReportRunStep(l.ctx, steps[0].ID, StepReport{State: store.RunApproved, By: "ben"}); err == nil {
		t.Fatal("a report by ben was taken; only auto is ever named")
	}
	if _, err := l.flow.ReportRunStep(l.ctx, steps[0].ID, StepReport{State: store.RunApproved, By: AnswerByAuto}); err != nil {
		t.Fatal(err)
	}
	if got := l.request(raised.ID); got.State != store.RequestAnswered || string(got.Answer) != `{"decision":"approved","by":"auto"}` {
		t.Fatalf("the run's request is %s %s; want answered, approved by auto", got.State, got.Answer)
	}
}
