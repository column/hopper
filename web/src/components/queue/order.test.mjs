// Run with `npm test`, which compiles order.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { nextNeedsYou, nextWaiting, openCards, orderTasks, scrollToShow } from "../../../.test-out/components/queue/order.js";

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

test("leaving needs you moves to the task now in its place, or the group's last", () => {
  const queue = [
    { id: "a", state: "needs you" },
    { id: "b", state: "needs you" },
    { id: "done", state: "working" },
  ];
  assert.equal(nextNeedsYou(queue, 0)?.id, "a");
  assert.equal(nextNeedsYou(queue, 1)?.id, "b");
  assert.equal(nextNeedsYou(queue, 2)?.id, "b");
  assert.equal(nextNeedsYou([{ id: "done", state: "working" }], 0), null);
});

test("the list scrolls only as far as it takes to show the row below the title", () => {
  const box = { top: 100, bottom: 500 };
  assert.equal(scrollToShow({ top: 200, bottom: 240 }, box, 40), 0);
  assert.equal(scrollToShow({ top: 520, bottom: 560 }, box, 40), 68);
  assert.equal(scrollToShow({ top: 120, bottom: 160 }, box, 40), -28);
});
