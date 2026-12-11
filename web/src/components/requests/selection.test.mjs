// Run with `npm test`, which compiles selection.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { blocked, finished, toggle } from "../../../.test-out/components/requests/selection.js";

const step = (n, extra = {}) => ({ step: n, run_id: "r", tool: "kubectl", state: "awaiting approval", reported: true, ...extra });

test("toggling leaves a step out and selects it again", () => {
  const steps = [step(1), step(2)];
  const out = toggle(steps, new Set([1, 2]), 2);
  assert.deepEqual([...out], [1]);
  assert.deepEqual([...toggle(steps, out, 2)].sort(), [1, 2]);
});

test("a step already decided cannot be toggled", () => {
  const steps = [step(1, { state: "succeeded" }), step(2)];
  assert.deepEqual([...toggle(steps, new Set([2]), 1)], [2]);
});

test("a selected step cannot read a capture from a left-out step", () => {
  const steps = [step(1, { capture: { pod: ".metadata.name" } }), step(2, { uses: ["pod"] }), step(3)];
  assert.match(blocked(steps, new Set([2, 3])), /Step 2 uses \{\{pod\}\}, which step 1 captures/);
  assert.equal(blocked(steps, new Set([1, 2])), "");
  assert.equal(blocked(steps, new Set([1, 3])), "");
});

test("a later step that captures the same name stands in for a skipped one", () => {
  const steps = [step(1, { capture: { id: ".id" } }), step(2, { capture: { id: ".id" } }), step(3, { uses: ["id"] })];
  assert.equal(blocked(steps, new Set([2, 3])), "");
  assert.match(blocked(steps, new Set([1, 3])), /Step 3 uses \{\{id\}\}, which step 2 captures/);
});

test("a run is finished once every step has ended, whatever the ending", () => {
  assert.equal(finished([step(1, { state: "succeeded" }), step(2, { state: "failed" }), step(3, { state: "omitted" })]), true);
  assert.equal(finished([step(1, { state: "succeeded" }), step(2, { state: "running" })]), false);
  assert.equal(finished([step(1, { state: "approved" })]), false);
  assert.equal(finished([]), false);
});
