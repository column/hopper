// Run with `npm test`, which compiles order.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { nextWaiting, openCards, orderQueue, orderTasks } from "../../../.test-out/components/queue/order.js";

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

test("an answered task moves the selection to the next one still waiting", () => {
  const tasks = orderTasks(rows);
  assert.equal(nextWaiting(tasks, "t3", new Set()).id, "t4");
  assert.equal(nextWaiting(tasks, "t3", new Set(["r2"])).id, "t1");
  assert.equal(nextWaiting(tasks, "t1", new Set()).id, "t3");
  assert.equal(nextWaiting(tasks, "t2", new Set()).id, "t3");
  assert.equal(nextWaiting(tasks, "t6", new Set()).id, "t3");
  assert.equal(nextWaiting(tasks, "t3", new Set(["r2", "r3"])), null);
});

test("chats are kept apart, one that needs Ben first, then the newest", () => {
  const at = (m) => `2026-12-09T10:0${m}:00Z`;
  const queue = orderQueue([
    { id: "t1", kind: "task", state: "waiting", requests: [], created_at: at(1) },
    { id: "c1", kind: "chat", state: "waiting", requests: [], created_at: at(1) },
    { id: "c2", kind: "chat", state: "waiting", requests: [], created_at: at(3) },
    { id: "c3", kind: "chat", state: "needs you", requests: [], created_at: at(2) },
    { id: "t2", kind: "task", state: "needs you", requests: [], created_at: at(2) },
  ]);
  assert.deepEqual(queue.tasks.map((r) => r.id), ["t2", "t1"]);
  assert.deepEqual(queue.chats.map((r) => r.id), ["c3", "c2", "c1"]);
});
