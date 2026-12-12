// Run with `npm test`, which compiles models.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { modelOptions } from "../../../.test-out/components/terminal/models.js";

test("a harness's models follow its default", () => {
  assert.deepEqual(modelOptions(["gpt-6.3-astra", "gpt-6.2-sol"], ""), ["", "gpt-6.3-astra", "gpt-6.2-sol"]);
});

test("the agent's own model stays when the list lacks it", () => {
  assert.deepEqual(modelOptions(["opus", "sonnet"], "claude-opus-5-5"), ["", "opus", "sonnet", "claude-opus-5-5"]);
  assert.deepEqual(modelOptions(["opus", "sonnet"], "opus"), ["", "opus", "sonnet"]);
});

test("a harness with no list is typed", () => {
  assert.equal(modelOptions(undefined, "opus"), null);
  assert.equal(modelOptions([], ""), null);
});
