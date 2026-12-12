// Run with `npm test`, which compiles home.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { homeOf, nextNeedsYouItem, nextToAnswer, planLine, planOf, planWhere, railItems, stepBar, upPath } from "../../../.test-out/components/home/home.js";

const req = (id) => ({ id, created_at: "2026-12-09T10:00:00Z" });
const row = (id, state, kind = "task", requests = []) => ({ id, state, kind, requests, ticket: id.toUpperCase() });
const plan = (id, tickets, more = {}) => ({
  task_id: id,
  ticket: id.toUpperCase(),
  title: id,
  stage: "implementing",
  goal: "",
  where: "",
  next: "",
  auto: false,
  steps: [],
  waiting: 0,
  pending_checks: [],
  tickets,
  reopened: [],
  ...more,
});

const rows = [
  row("calm", "working", "plan"),
  row("c1", "working"),
  row("busy", "working", "plan"),
  row("b1", "needs you", "task", [req("q1")]),
  row("b2", "waiting"),
  row("lone", "needs you", "task", [req("q2")]),
  row("chat", "working", "chat"),
];
const view = { rows, plans: [plan("calm", ["c1"], { parent_id: "p-calm" }), plan("busy", ["b1", "b2"], { waiting: 1 })] };

test("home lists the plans, those needing Ben first, then the tasks and chats under no plan", () => {
  const home = homeOf(view, new Set());
  assert.deepEqual(home.plans.map((p) => p.task_id), ["busy", "calm"]);
  assert.deepEqual(home.rest.map((r) => r.id), ["lone", "chat"]);
});

test("a plan stops needing Ben once its tickets' cards are answered", () => {
  assert.deepEqual(homeOf(view, new Set(["q1"])).plans.map((p) => p.task_id), ["calm", "busy"]);
});

test("the rail opens the plan Ben is on to its open tickets, each needing Ben as the daemon says", () => {
  const home = homeOf(view, new Set());
  const line = (items) => items.map((i) => (i.kind === "task" && i.nested ? `  ${i.id}` : i.id));
  assert.deepEqual(line(railItems(home, rows, null)), ["busy", "calm", "lone", "chat"]);
  assert.deepEqual(line(railItems(home, rows, "busy")), ["busy", "  b1", "  b2", "calm", "lone", "chat"]);
  assert.deepEqual(
    railItems(home, rows, "busy").map((i) => i.needsYou),
    [true, true, false, false, true, false],
  );
  const sent = homeOf(view, new Set(["q1"]));
  assert.equal(railItems(sent, rows, null).find((i) => i.id === "busy").needsYou, true, "an answer not yet closed leaves the plan needing Ben");
});

test("u goes from a ticket to its plan, and from a plan or a task home", () => {
  assert.equal(upPath(view.plans, "b2"), "/plans/busy");
  assert.equal(upPath(view.plans, "busy"), "/");
  assert.equal(upPath(view.plans, "lone"), "/");
  assert.equal(planOf(view.plans, "c1")?.task_id, "calm");
  const closed = { kind: "task", parent_id: "p-calm" };
  assert.equal(planOf(view.plans, "c0", closed)?.task_id, "calm", "a closed ticket finds its plan by its parent");
  assert.equal(upPath(view.plans, "c0", closed), "/plans/calm");
  assert.equal(planOf(view.plans, "other", { kind: "task", parent_id: "p-x" }), undefined);
});

test("answering moves along the rail: nowhere while the row has cards, never into a closed plan's tickets", () => {
  const home = homeOf(view, new Set());
  const onBusy = railItems(home, rows, "busy");
  assert.equal(nextToAnswer(onBusy, rows, "b1", new Set(["q1"]))?.id, "lone");
  const onCalm = railItems(home, rows, "calm");
  assert.equal(nextToAnswer(onCalm, rows, "c1", new Set())?.id, "lone");
  assert.equal(nextToAnswer(onCalm, rows, "c1", new Set(["q2"]))?.id, "busy", "busy's ticket card is reached through its plan row");
  const twoCards = [...rows, row("b3", "needs you", "task", [req("q3")])];
  const busier = { rows: twoCards, plans: [view.plans[0], plan("busy", ["b1", "b2", "b3"], { waiting: 2 })] };
  const items = railItems(homeOf(busier, new Set()), twoCards, null);
  assert.equal(nextToAnswer(items, twoCards, "busy", new Set(["q1"])), null, "the plan still has a ticket's card");
});

test("a row that stops needing Ben moves to the next one that does, below it first", () => {
  const items = [
    { id: "a", needsYou: true },
    { id: "b", needsYou: false },
    { id: "c", needsYou: true },
    { id: "d", needsYou: false },
  ];
  assert.equal(nextNeedsYouItem(items, 1)?.id, "c");
  assert.equal(nextNeedsYouItem(items, 3)?.id, "c");
  assert.equal(nextNeedsYouItem([{ id: "x", needsYou: false }], 0), null);
});

test("a plan's lines: where it stands or its goal, its counts by step, auto and later checks", () => {
  const now = Date.parse("2026-12-12T12:00:00Z");
  const p = plan("p", [], {
    goal: "Plans first",
    steps: [
      { step: "todo", count: 3 },
      { step: "coding", count: 1 },
      { step: "done", count: 6 },
    ],
    auto: true,
    pending_checks: ["2026-12-19T15:00:00Z"],
  });
  assert.equal(planWhere(p), "Plans first");
  assert.equal(planWhere({ ...p, where: "Briefs landed" }), "Briefs landed");
  assert.deepEqual(planLine(p, now), { counts: "6 done · 1 coding · 3 todo", extra: ["auto", "1 check on Dec 19"] });
  assert.deepEqual(stepBar(p).map((s) => [s.step, s.share]), [["done", 0.6], ["coding", 0.1], ["todo", 0.3]]);
  assert.equal(planLine({ ...p, reopened: ["ENG-123"] }, now).counts, "done · ENG-123 reopened");
});
