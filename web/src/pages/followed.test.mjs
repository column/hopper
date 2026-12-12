// Run with `npm test`, which compiles followed.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { shownTask } from "../../.test-out/pages/followed.js";

const closed = { id: "task_2", closed_at: "2026-12-12T03:00:00Z" };

test("a queued task shows from the queue", () => {
  const queued = { id: "task_1" };
  assert.deepEqual(shownTask(queued, true, "task_1", { pending: false }), { row: queued, hold: false });
  assert.deepEqual(shownTask(queued, false, "task_1", { task: queued, pending: false }), { row: queued, hold: false });
});

test("a task never in the queue, as a closed task's URL opens, shows from its detail and holds the selection while it loads", () => {
  assert.deepEqual(shownTask(null, false, "task_2", { pending: true }), { row: null, hold: true });
  assert.deepEqual(shownTask(null, false, "task_2", { task: closed, pending: false }), { row: closed, hold: true });
});

test("a task that left the queue, as when Ben closes it, moves on", () => {
  assert.deepEqual(shownTask(null, true, "task_2", { task: closed, pending: false }), { row: null, hold: false });
});

test("a task whose detail is gone or another's moves on", () => {
  assert.deepEqual(shownTask(null, false, "task_2", { pending: false }), { row: null, hold: false });
  assert.deepEqual(shownTask(null, false, "task_2", { task: { id: "task_9" }, pending: false }), { row: null, hold: false });
});
