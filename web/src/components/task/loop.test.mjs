// Run with `npm test`, which compiles loop.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { skipLabel } from "../../../.test-out/components/task/loop.js";

const loop = (round, phase, waiting_on, extended = 0) => ({ round, phase, waiting_on, extended });

test("skipping says what it does now", () => {
  assert.equal(skipLabel(loop(2, "agent", "reviewer")), "End the agent review now and send the work to you");
  assert.equal(skipLabel(undefined), "Send the work to you when the coder finishes, with no agent review");
});
