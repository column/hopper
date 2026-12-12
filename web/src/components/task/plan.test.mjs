// Run with `npm test`, which compiles plan.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { decidedCard, decidedWhere, plannable, suggestionHeading, stepCounts, planPending, suggestionState, ticketLine, ticketStatus, verdictLabel } from "../../../.test-out/components/task/plan.js";

const now = Date.parse("2026-12-12T12:00:00");
const ticket = (over = {}) => ({ identifier: "ENG-8", title: "Schema", blocked_by: [], blocks: [], ...over });
const label = (t) => ticketStatus(t).label;

test("a ticket with no task says why", () => {
  assert.equal(label(ticket()), "No task yet");
  assert.equal(label(ticket({ hold: true })), "Held in Backlog");
});

test("a ticket's task says where its work is", () => {
  assert.equal(label(ticket({ task_id: "t", stage: "queued", blocked_by: ["ENG-7"] })), "Waiting on blockers");
  assert.equal(label(ticket({ task_id: "t", stage: "queued" })), "Queued");
  assert.equal(label(ticket({ task_id: "t", stage: "pr", pr_number: 12, pr_state: "open" })), "PR #12");
  assert.deepEqual(ticketStatus(ticket({ task_id: "t", stage: "closed", closed: true, pr_number: 12, pr_state: "merged" })), { label: "Merged #12", tone: "good" });
  assert.equal(label(ticket({ task_id: "t", stage: "closed", closed: true, landed_sha: "abc" })), "Landed");
  assert.equal(label(ticket({ task_id: "t", stage: "closed", closed: true })), "Dropped");
  assert.equal(label(ticket({ task_id: "t", stage: "implementing" })), "Implementing");
  assert.deepEqual(ticketStatus(ticket({ task_id: "t", stage: "rollout", pr_number: 12, pr_state: "merged", finished: "completed" })), { label: "Rolling out #12", tone: "plain" });
});

test("a ticket finished in Linear says so over its task's stage", () => {
  assert.deepEqual(ticketStatus(ticket({ task_id: "t", stage: "coding", finished: "completed" })), { label: "Done in Linear", tone: "good" });
  assert.equal(label(ticket({ task_id: "t", stage: "queued", finished: "canceled" })), "Dropped");
});

test("the count is of the tickets at each step", () => {
  assert.equal(stepCounts(undefined), "");
  assert.equal(stepCounts([{ step: "todo", count: 1 }, { step: "shipping", count: 2 }, { step: "done", count: 3 }]), "1 todo · 2 shipping · 3 done");
});

test("a ticket's line gives its step unless its status says it", () => {
  assert.equal(ticketLine(ticket({ task_id: "t", stage: "coding", step: "coding" }), now), "Coding");
  assert.equal(ticketLine(ticket({ task_id: "t", stage: "landed", landed_sha: "abc", step: "shipping" }), now), "Shipping · Landed");
  assert.equal(ticketLine(ticket({ task_id: "t", stage: "pr", pr_number: 4, pr_state: "merged", step: "done" }), now), "Done · Merged #4");
  assert.equal(ticketLine(ticket(), now), "No task yet");
  assert.equal(ticketLine(ticket({ task_id: "t", stage: "closed", step: "done", pending_checks: ["2026-12-19T10:00:00"] }), now), "Done · Dropped · 1 check on Dec 19");
  assert.equal(ticketLine(ticket({ task_id: "t", stage: "checking", step: "validating", pending_checks: ["2026-12-19T10:00:00"] }), now), "Validating · Checking");
  assert.equal(ticketLine(ticket({ task_id: "t", stage: "closed", closed: true, landed_sha: "abc", step: "done", check_states: ["passed", "failed"] }), now), "Done · Landed · 2 checks, 1 failed");
});

test("only a queued or coding task with a ticket can be made a plan", () => {
  const task = (over = {}) => ({ kind: "task", stage: "queued", ticket: "ENG-5", ...over });
  assert.ok(plannable(task()));
  assert.ok(plannable(task({ stage: "coding" })));
  assert.ok(!plannable(task({ stage: "review" })));
  assert.ok(!plannable(task({ ticket: "" })));
  assert.ok(!plannable(task({ kind: "chat" })));
  assert.ok(!plannable(task({ kind: "plan", stage: "shaping" })));
  assert.ok(!plannable(task({ closed_at: "2026-12-11T00:00:00Z" })));
});

test("a paused ticket says so until it lands", () => {
  assert.deepEqual(ticketStatus(ticket({ task_id: "t", stage: "coding", pause_reason: "the schema changed" })), { label: "Paused", tone: "warn" });
  assert.equal(label(ticket({ task_id: "t", stage: "landed", landed_sha: "abc", pause_reason: "late" })), "Landed");
});

test("a suggestion says what it is, who made it and where it stands", () => {
  const sg = (over = {}) => ({ id: "sg-1", kind: "ticket", from_task: "task_1", from_ticket: "ENG-8", what: "w", why: "y", at: "", ...over });
  assert.equal(suggestionHeading(sg()), "New ticket · from ENG-8");
  assert.equal(suggestionHeading(sg({ kind: "change", ticket: "ENG-9" })), "Change to ENG-9 · from ENG-8");
  assert.equal(suggestionHeading(sg({ kind: "design", from_ticket: "" })), "Design · from task_1");
  assert.equal(suggestionState(sg()), "Waiting");
  assert.equal(suggestionState(sg({ request_id: "req_1" })), "On a card");
  assert.equal(suggestionState(sg({ request_id: "req_1", decided: true })), "Decided");
  assert.equal(suggestionState(sg({ decided: true, decided_by: "planner", verdict: "rejected" })), "Planner rejected");
  assert.equal(suggestionState(sg({ decided: true, decided_by: "ben", verdict: "accepted" })), "Ben accepted");
});

test("a verdict on Ben's card is proposed until the card is approved", () => {
  assert.equal(verdictLabel({ verdict: "accepted", request_id: "req_1" }), "Proposes to accept");
  assert.equal(verdictLabel({ verdict: "rejected", decided: true }), "Rejected");
});

test("a decision names its card and where it was made", () => {
  const d = (over = {}) => ({ at: "2026-12-12T03:00:00Z", task_id: "task_1", card: "question", asked: "Which?", chose: "This", link: "/tasks/task_1", ...over });
  assert.equal(decidedCard(d()), "Question");
  assert.equal(decidedCard(d({ card: "run_grant" })), "Grant");
  assert.equal(decidedCard(d({ card: "suggestion" })), "Suggestion");
  assert.equal(decidedCard(d({ card: "someday" })), "Someday");
  assert.equal(decidedWhere(d({ ticket: "ENG-8" })), "ENG-8");
  assert.equal(decidedWhere(d()), "task_1");
});

test("the plan lists its tickets' later checks, which it does not wait for", () => {
  assert.equal(planPending([ticket(), ticket({ pending_checks: ["2026-12-19T10:00:00"] }), ticket({ pending_checks: ["2026-12-30T10:00:00"] })], now), "2 checks pending, last on Dec 30");
  assert.equal(planPending([ticket()], now), "");
});
