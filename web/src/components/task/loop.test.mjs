// Run with `npm test`, which compiles loop.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { loopLine, skipLabel } from "../../../.test-out/components/task/loop.js";

const loop = (round, phase, waiting_on, extended = 0) => ({ round, phase, waiting_on, extended });

test("an agent review says the round and whose move it is", () => {
  assert.equal(loopLine(loop(1, "agent", "reviewer")), "Agent review, round 1: the reviewer's turn");
  assert.equal(loopLine(loop(2, "agent", "coder")), "Agent review, round 2: the coder is fixing what the reviewer found");
  assert.equal(loopLine(loop(6, "agent", "reviewer", 1)), "Agent review, round 6, 1 past the cap: the reviewer's turn");
});

test("Ben's phase says how the agent review went", () => {
  assert.equal(loopLine(loop(1, "ben", "coder")), "No agent review: the work comes to you when the coder finishes");
  assert.equal(loopLine(loop(3, "ben", "ben")), "Agent review ended in round 3");
});

test("skipping says what it does now", () => {
  assert.equal(skipLabel(loop(2, "agent", "reviewer")), "End the agent review now and send the work to you");
  assert.equal(skipLabel(undefined), "Send the work to you when the coder finishes, with no agent review");
});
