// Run with `npm test`, which compiles order.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { openCards, orderTasks, parentsOf } from "../../../.test-out/components/queue/order.js";

const req = (id, at) => ({ id, created_at: `2026-12-09T10:0${at}:00Z` });
const rows = [
  { id: "t1", state: "needs you", requests: [req("r3", 3)] },
  { id: "t2", state: "waiting", requests: [] },
  { id: "t3", state: "needs you", requests: [req("r4", 4), req("r1", 1)] },
  { id: "t4", state: "needs you", requests: [req("r2", 2)] },
  { id: "t5", state: "working", requests: [] },
  { id: "t6", state: "needs you", requests: [] },
];

test("each task is listed once, by state, those waiting longest on Ben first", () => {
  assert.deepEqual(
    orderTasks(rows).map((r) => r.id),
    ["t3", "t4", "t1", "t6", "t5", "t2"],
  );
});

test("a task's cards are its unanswered requests, oldest first", () => {
  assert.deepEqual(
    openCards(rows[2], new Set()).map((r) => r.id),
    ["r1", "r4"],
  );
  assert.deepEqual(
    openCards(rows[2], new Set(["r1"])).map((r) => r.id),
    ["r4"],
  );
});

test("a chat sorts exactly like a task, in its state's group", () => {
  const chat = (id, state, requests) => ({ id, kind: "chat", state, requests });
  const mixed = [
    { id: "t1", kind: "task", state: "waiting", requests: [] },
    chat("c1", "needs you", [req("r2", 2)]),
    { id: "t2", kind: "task", state: "needs you", requests: [req("r1", 1)] },
    chat("c2", "waiting", []),
  ];
  assert.deepEqual(orderTasks(mixed).map((r) => r.id), ["t2", "c1", "t1", "c2"]);
});

test("tasks under one parent sit together, a plan ahead of its tickets", () => {
  const waf = { id: "p-waf", ticket: "ENG-9", title: "WAF improvements", kind: "issue" };
  const sec = { id: "p-sec", title: "Infra: Security", kind: "project" };
  const view = {
    rows: [{ id: "plan", kind: "plan", ticket: "ENG-9" }],
    groups: [
      { parent: sec, tasks: ["plan"] },
      { parent: waf, tasks: ["a", "c", "w1"] },
      { parent: null, tasks: ["b"] },
    ],
  };
  const parents = parentsOf(view);
  assert.equal(parents.get("plan"), waf);
  const r = (id, state, kind = "task", requests = []) => ({ id, state, kind, requests });
  const rows = [r("a", "needs you", "task", [req("r1", 1)]), r("b", "needs you", "task", [req("r2", 2)]), r("c", "needs you", "task", [req("r3", 3)]), r("plan", "working", "plan"), r("w1", "working"), r("lone", "waiting")];
  const ordered = orderTasks(rows, parents);
  assert.deepEqual(ordered.map((x) => x.id), ["a", "c", "b", "plan", "w1", "lone"]);
});
