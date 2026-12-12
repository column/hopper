// Run with `npm test`, which compiles pulls.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { ciText, closeDoes, liveCI, commentCleared, parseLogins, requestDoes, toggle, whyText } from "../../../.test-out/components/requests/pulls.js";

test("why the reviewers card is up", () => {
  assert.equal(whyText("reviewbot_deferred"), "column-reviewbot deferred to a person");
  assert.equal(whyText("review_required"), "GitHub still needs a review");
  assert.equal(whyText("reviewbot_stuck"), "column-reviewbot still requests changes after two rounds");
  assert.equal(whyText("first"), "Nobody has been asked yet");
});

test("picking toggles", () => {
  assert.deepEqual(toggle([], "alice"), ["alice"]);
  assert.deepEqual(toggle(["alice", "bob"], "alice"), ["bob"]);
});

test("typed logins", () => {
  assert.deepEqual(parseLogins("@alice, bob  column/eng-ops,alice"), { logins: ["alice", "bob", "column/eng-ops"], bad: [] });
  assert.deepEqual(parseLogins("alice -bad"), { logins: ["alice"], bad: ["-bad"] });
});

test("the buttons say what they do", () => {
  assert.equal(requestDoes(["column-reviewbot", "alice"], 7), "Ask column-reviewbot, alice for a review on PR #7; hopper waits for them");
  assert.equal(
    closeDoes("ENG-2", "Validation", "Merged."),
    "Stop the sessions, remove the worktree and local branch, post the comment on ENG-2 and move ENG-2 to Validation",
  );
  assert.equal(closeDoes(undefined, "Validation", "Merged."), "Stop the sessions and remove the worktree and local branch");
  assert.equal(
    closeDoes("ENG-2", "Validation", ""),
    "Stop the sessions, remove the worktree and local branch and move ENG-2 to Validation",
  );
  assert.equal(commentCleared("Merged.", "  "), true);
  assert.equal(commentCleared("Merged.", "Shipped."), false);
  assert.equal(commentCleared("", ""), false);
  assert.equal(commentCleared(undefined, ""), false);
});

test("the cards name CI's state as the chip does", () => {
  assert.equal(ciText("pending"), "CI running");
  assert.equal(ciText("failing"), "CI failed");
  assert.equal(ciText("passing"), "CI passed");
});

test("a PR card shows the task's live CI for its own PR", () => {
  assert.equal(liveCI("pending", 1, { number: 1, ci: "failing" }), "failing");
  assert.equal(liveCI("pending", 1, { number: 2, ci: "failing" }), "pending");
  assert.equal(liveCI("pending", 1, undefined), "pending");
  assert.equal(liveCI("pending", 1, { number: 1, ci: "" }), "pending");
});
