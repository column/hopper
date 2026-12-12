// Run with `npm test`, which compiles reviewing.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { approval, commentsChoice, diffDoc, draftCount, forBenText, nextIsForBen, readyOptions, redirect, reviewTitle, stageTitle } from "../../../.test-out/components/requests/reviewing.js";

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
  assert.deepEqual(approval({ checkpoint: "before_pr", lands: true }).label, "Land on main");
  assert.equal(approval({ next: "Add the index" }).does, "The agent goes on to: Add the index");
  const forBen = approval({ next: "Ben: Move ENG-1 to Done in Linear" });
  assert.equal(forBen.does, "The agent carries on with its brief");
  assert.ok(!forBen.does.includes("Move ENG-1"));
  assert.equal(redirect({ checkpoint: "before_pr" }).label, "Ask for changes");
  assert.match(redirect({ checkpoint: "before_pr" }).does, /then the agent review runs again$/);
  const off = redirect({ checkpoint: "before_pr" }, false).does;
  assert.match(off, /the coder makes the changes, then the card comes back to you$/);
  assert.ok(!off.includes("agent review"));
});

test("drafts are counted, and the bar says where they go", () => {
  const threads = [
    { comments: [{ state: "draft" }] },
    { comments: [{ state: "answered" }, { state: "sent" }, { state: "draft" }] },
    { comments: [{ state: "resolved" }] },
  ];
  assert.equal(draftCount(threads), 2);
  assert.equal(draftCount([]), 0);
  assert.equal(commentsChoice({}, 2).label, "Send comments");
  assert.equal(commentsChoice({}, 1).does, "The agent gets your 1 comment as your answer");
  assert.match(commentsChoice({ checkpoint: "before_pr" }, 3).does, /^The coder gets your 3 comments and replies in each thread/);
  assert.equal(approval({}, 2).does, "The agent carries on with its brief. Your 2 drafts stay unsent");
  assert.equal(approval({}, 1).does, "The agent carries on with its brief. Your 1 draft stays unsent");
  assert.equal(approval({}, 0).does, "The agent carries on with its brief");
});

test("d opens the card's diff, else the task's newest", () => {
  const docs = [
    { id: "d-1", kind: "diff", created_at: "2026-12-09T10:00:00Z" },
    { id: "d-2", kind: "diff", created_at: "2026-12-09T11:00:00Z" },
    { id: "m-1", kind: "markdown", created_at: "2026-12-09T12:00:00Z" },
  ];
  assert.equal(diffDoc([{ kind: "diff", doc_id: "d-1" }], docs), "d-1");
  assert.equal(diffDoc([{ kind: "doc", doc_id: "m-1" }], docs), "d-2");
  assert.equal(diffDoc([], [docs[2]]), null);
});

test("a ready card's buttons are the agent's options", () => {
  const card = {
    stage: "ben",
    options: [
      { label: "Approve → land on main", action: "land" },
      { label: "Send comments", action: "comments" },
      { label: "Split it in two", action: "split" },
    ],
  };
  const none = readyOptions(card, 0);
  assert.deepEqual(
    none.map((o) => [o.option, o.label, o.action]),
    [
      [1, "Approve → land on main", "land"],
      [3, "Split it in two", "split"],
    ],
  );
  assert.match(none[0].does, /^Approve the diff: the coder lands it on main/);
  assert.equal(none[1].does, "The agent gets your choice");
  const two = readyOptions(card, 2);
  assert.deepEqual(two.map((o) => o.option), [1, 2, 3]);
  assert.match(two[1].does, /^The coder gets your 2 comments/);
  assert.match(two[0].does, /Your 2 drafts stay unsent$/);
  assert.match(readyOptions({ options: [{ label: "Approve → open PR", action: "pr" }] }, 0)[0].does, /opens the pull request$/);
  assert.deepEqual(readyOptions({}, 3), []);
  assert.match(readyOptions({ stage: "filing", options: [{ label: "Approve", action: "approve" }] }, 0)[0].does, /^Approve the tickets: hopper files them/);
  assert.match(readyOptions({ stage: "slicing", options: [{ label: "Approve", action: "approve" }] }, 0)[0].does, /^Approve the plan/);
  assert.equal(stageTitle("filing"), "Tickets ready to file");
  assert.equal(stageTitle("merge"), "Ready to merge");
  assert.equal(stageTitle(undefined), null);
  assert.equal(redirect({ stage: "ben", checkpoint: "before_pr" }).label, "Write a note");
});

test("a plan's look ticket's card is titled as a look, whatever its stage", () => {
  assert.equal(reviewTitle({ checkpoint: "before_pr", stage: "ben", look: true }), "Look before it ships");
  assert.equal(reviewTitle({ checkpoint: "before_pr", stage: "ben" }), "Ready for your review");
});
