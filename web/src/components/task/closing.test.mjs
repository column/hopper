import assert from "node:assert/strict";
import { test } from "node:test";
import { closeDoes } from "../../../.test-out/components/task/closing.js";

test("what closing by hand does", () => {
  assert.equal(
    closeDoes("ENG-2", "Validation", true),
    "Stop the sessions, cancel its open cards, remove the worktree and local branch and move ENG-2 to Validation unless it is done",
  );
  assert.equal(closeDoes(undefined, "Validation", false), "Stop the sessions and cancel its open cards");
  assert.equal(closeDoes("ENG-2", undefined, false), "Stop the sessions and cancel its open cards");
});
