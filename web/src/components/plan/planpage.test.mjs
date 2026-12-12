// Run with `npm test`, which compiles planpage.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import {
  boardLanes,
  cardGroup,
  checkCount,
  citedDecisions,
  grouped,
  planTaskIds,
  readTicketsView,
  shipLine,
  stepTotals,
  subPlans,
  waitingOn,
  writeTicketsView,
} from "../../../.test-out/components/plan/planpage.js";

const req = (id, task_id, type, payload = {}, created_at = "2026-12-12T10:00:00Z") => ({ id, task_id, type, payload, title: "", created_at, state: "open", raised_by: "agent", choices: [] });
const row = (id, requests) => ({ id, kind: "task", requests });

test("the plan's tasks are its own and its tickets' that have one", () => {
  const ids = planTaskIds("p", { tickets: [{ task_id: "a" }, { identifier: "ENG-2" }, { task_id: "b" }] });
  assert.deepEqual([...ids], ["p", "a", "b"]);
});

test("a sub-plan's cards wait on its own page, not its parent plan's", () => {
  const rows = [
    { id: "p", kind: "plan", requests: [req("q-p", "p", "question")] },
    { id: "sub", kind: "plan", requests: [req("q-s", "sub", "question")] },
    row("a", [req("q-a", "a", "question")]),
  ];
  const ids = planTaskIds("p", { tickets: [{ task_id: "a" }, { task_id: "sub", plan: true }] });
  assert.deepEqual([...ids], ["p", "a"]);
  assert.deepEqual(waitingOn(rows, ids, "p", new Set()).map((c) => c.request.id), ["q-p", "q-a"]);
});

test("cards go where Ben batches them", () => {
  assert.equal(cardGroup(req("1", "t", "run")), "approve");
  assert.equal(cardGroup(req("1", "t", "run_grant")), "approve");
  assert.equal(cardGroup(req("1", "t", "question", { action: "check_failed" })), "failed");
  assert.equal(cardGroup(req("1", "t", "question", { action: "loop_cap" })), "stuck");
  assert.equal(cardGroup(req("1", "t", "error")), "stuck");
  assert.equal(cardGroup(req("1", "t", "problem")), "stuck");
  assert.equal(cardGroup(req("1", "t", "question", { text: "?" })), "decide");
  assert.equal(cardGroup(req("1", "t", "review")), "decide");
  assert.equal(cardGroup(req("1", "t", "reviewers", { why: "reviewbot_stuck", suggested: [] })), "stuck");
  assert.equal(cardGroup(req("1", "t", "reviewers", { why: "first", suggested: [] })), "decide");
});

test("waiting on you is the plan's and its tickets' open cards, by group, unsent", () => {
  const rows = [
    row("a", [req("q-a", "a", "question", {}, "2026-12-12T09:00:00Z"), req("r-a", "a", "run")]),
    row("p", [req("q-p", "p", "question", {}, "2026-12-12T11:00:00Z")]),
    row("other", [req("q-o", "other", "question")]),
    row("b", [req("q-b", "b", "question", { action: "check_failed" })]),
  ];
  const cards = waitingOn(rows, new Set(["p", "a", "b"]), "p", new Set(["r-a"]));
  assert.deepEqual(cards.map((c) => c.request.id), ["q-p", "q-a", "q-b"]);
  assert.deepEqual(grouped(cards).map((g) => [g.group, g.cards.length]), [["decide", 2], ["failed", 1]]);
});

test("a card shows the decisions it cites, in the brief's order", () => {
  const decisions = [{ id: "D-1", text: "one" }, { id: "D-3", text: "three" }, { id: "D-10", text: "ten" }];
  const card = { title: "Ship it?", payload: { text: "Per D-10 and D-1", context: "not D-100" } };
  assert.deepEqual(citedDecisions(card, decisions).map((d) => d.id), ["D-1", "D-10"]);
  assert.deepEqual(citedDecisions({ title: "x", payload: { summary: "nothing" } }, decisions), []);
  assert.deepEqual(citedDecisions({ title: "x", payload: { summary: "See D-3." } }, decisions).map((d) => d.id), ["D-3"]);
});

test("the board has one unlabelled lane for one repo, and a lane per repo otherwise", () => {
  const t = (identifier, step, repo) => ({ identifier, step, repo, blocked_by: [], blocks: [] });
  const one = boardLanes([t("A", "coding", "hopper"), t("B", undefined, "hopper"), t("C", "done", "hopper")]);
  assert.equal(one.length, 1);
  assert.equal(one[0].repo, "");
  assert.deepEqual(one[0].columns.todo.map((x) => x.identifier), ["B"]);
  assert.deepEqual(one[0].columns.coding.map((x) => x.identifier), ["A"]);
  const two = boardLanes([t("A", "coding", "hopper"), t("B", "coding", "column"), t("C", "coding", "hopper")]);
  assert.deepEqual(two.map((l) => [l.repo, l.columns.coding.map((x) => x.identifier)]), [["hopper", ["A", "C"]], ["column", ["B"]]]);
  assert.deepEqual(stepTotals([t("A", "coding"), t("B"), t("C", "coding")]), { todo: 1, coding: 2, shipping: 0, validating: 0, done: 0 });
});

test("a sub-plan is a row of its own, in no column and no count", () => {
  const tickets = [
    { identifier: "A", step: "coding", blocked_by: [], blocks: [] },
    { identifier: "S", step: "", task_id: "sub", plan: true, blocked_by: [], blocks: [] },
    { identifier: "B", step: "", blocked_by: [], blocks: [] },
  ];
  const [lane] = boardLanes(tickets);
  assert.deepEqual(Object.values(lane.columns).flat().map((t) => t.identifier), ["B", "A"]);
  assert.deepEqual(stepTotals(tickets), { todo: 1, coding: 1, shipping: 0, validating: 0, done: 0 });
  assert.deepEqual(subPlans(tickets).map((t) => t.identifier), ["S"]);
});

test("a ticket's checks and ship line read short", () => {
  assert.equal(checkCount(undefined), "");
  assert.equal(checkCount(["passed", "failed"]), "2 checks, 1 failed");
  assert.equal(checkCount(["passed"]), "1 check passed");
  assert.equal(checkCount(["accepted", "cancelled"]), "1 check, 1 failed");
  assert.equal(checkCount(["waiting", "waiting"]), "2 checks");
  assert.equal(checkCount(["passed", "waiting", "cancelled"]), "2 checks, 1 open");
  assert.equal(shipLine({ landed_sha: "a1b2c3d4e5" }), "a1b2c3d");
  assert.equal(shipLine({ pr_number: 12 }), "PR #12");
  assert.equal(shipLine({}), "");
});

test("the board or list choice is remembered, board by default", () => {
  const store = new Map();
  const storage = { getItem: (k) => store.get(k) ?? null, setItem: (k, v) => store.set(k, v) };
  assert.equal(readTicketsView(storage), "board");
  writeTicketsView(storage, "list");
  assert.equal(readTicketsView(storage), "list");
  const broken = { getItem: () => { throw new Error("blocked"); }, setItem: () => { throw new Error("blocked"); } };
  assert.equal(readTicketsView(broken), "board");
  writeTicketsView(broken, "list");
});
