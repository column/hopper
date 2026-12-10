// Run with `npm test`, which compiles reviewing.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { approval, diffLineKind, forBenText, nextIsForBen, redirect } from "../../../.test-out/components/requests/reviewing.js";

test("a next step addressed to Ben is his", () => {
  for (const next of ["Ben: Move ENG-39152 to Done in Linear with the summary given", "ben, merge it", "For Ben: run it", "Ben — check"]) {
    assert.equal(nextIsForBen(next), true, next);
  }
  assert.equal(forBenText("Ben: Move ENG-1 to Done"), "Move ENG-1 to Done");
  for (const next of ["Open the PR", "Benchmark the query", "Ask Ben whether to merge", "", undefined]) {
    assert.equal(nextIsForBen(next), false, String(next));
  }
});

test("approve says what happens", () => {
  assert.deepEqual(approval({ checkpoint: "before_pr", next: "Ben: merge" }).label, "Open the PR");
  assert.equal(approval({ next: "Add the index" }).does, "The agent goes on to: Add the index");
  const forBen = approval({ next: "Ben: Move ENG-1 to Done in Linear" });
  assert.equal(forBen.does, "The agent carries on with its brief");
  assert.ok(!forBen.does.includes("Move ENG-1"));
  assert.equal(redirect({ checkpoint: "before_pr" }).label, "Ask for changes");
});

test("diff lines are classed", () => {
  assert.equal(diffLineKind("diff --git a/x b/x"), "file");
  assert.equal(diffLineKind("--- a/x"), "meta");
  assert.equal(diffLineKind("+++ b/x"), "meta");
  assert.equal(diffLineKind("@@ -1 +1 @@"), "hunk");
  assert.equal(diffLineKind("+y"), "add");
  assert.equal(diffLineKind("-x"), "del");
  assert.equal(diffLineKind("--x"), "del");
  assert.equal(diffLineKind(" same"), "context");
});
