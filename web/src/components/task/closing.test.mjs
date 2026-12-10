import assert from "node:assert/strict";
import { test } from "node:test";
import { closeDoes, unpushedWarning } from "../../../.test-out/components/task/closing.js";

test("what closing by hand does", () => {
  assert.equal(
    closeDoes("ENG-2", "Validation", true),
    "Stop the sessions, cancel its open cards, remove the worktree and local branch and move ENG-2 to Validation unless it is done",
  );
  assert.equal(closeDoes(undefined, "Validation", false), "Stop the sessions and cancel its open cards");
  assert.equal(closeDoes("ENG-2", undefined, false), "Stop the sessions and cancel its open cards");
});

test("unpushed work is named, and nothing is said without it", () => {
  assert.equal(
    unpushedWarning("2 uncommitted changes and 1 commit on eng-2-x not on any remote"),
    "This worktree has 2 uncommitted changes and 1 commit on eng-2-x not on any remote. Closing would delete it, so only Keep worktree is offered; or push it first.",
  );
  assert.equal(unpushedWarning(""), "");
});
