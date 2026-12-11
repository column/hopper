// Run with `npm test`, which compiles plan.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { ticketCounts, ticketStatus } from "../../../.test-out/components/task/plan.js";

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
});

test("a ticket finished in Linear says so over its task's stage", () => {
  assert.deepEqual(ticketStatus(ticket({ task_id: "t", stage: "coding", finished: "completed" })), { label: "Done in Linear", tone: "good" });
  assert.equal(label(ticket({ task_id: "t", stage: "queued", finished: "canceled" })), "Dropped");
});

test("the count is of the tickets landed or dropped", () => {
  assert.equal(ticketCounts([]), "");
  assert.equal(
    ticketCounts([ticket({ task_id: "a", stage: "landed", landed_sha: "x" }), ticket({ task_id: "b", stage: "closed", closed: true }), ticket({ finished: "completed" }), ticket()]),
    "3 of 4 landed or dropped",
  );
});
