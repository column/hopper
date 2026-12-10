// Run with `npm test`, which compiles toggles.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { flipped, toggleFor, toggles, toggleTitle } from "../../../.test-out/components/task/toggles.js";

const all = { agent_review: true, before_pr: true, before_reviewers: true, before_merge: true };

test("there is a toggle for each setting, each on its own key", () => {
  assert.deepEqual(
    toggles.map((t) => t.name),
    ["agent_review", "before_pr", "before_reviewers", "before_merge"],
  );
  assert.equal(new Set(toggles.map((t) => t.key)).size, toggles.length);
});

test("a toggle is flipped by shift and its letter only", () => {
  assert.equal(toggleFor({ key: "A", shiftKey: true })?.name, "agent_review");
  assert.equal(toggleFor({ key: "M", shiftKey: true })?.name, "before_merge");
  assert.equal(toggleFor({ key: "a", shiftKey: false }), undefined);
  assert.equal(toggleFor({ key: "X", shiftKey: true }), undefined);
});

test("the title says what the setting does now and what the key does", () => {
  const merge = toggles.find((t) => t.name === "before_merge");
  assert.equal(toggleTitle(merge, all), "Ask before merge: on. You merge the PR. Shift+M turns it off.");
  assert.match(toggleTitle(merge, { ...all, before_merge: false }), /^Ask before merge: off\. .*branch protection still applies\. Shift\+M turns it on\.$/);
});

test("flipping changes only that setting", () => {
  assert.deepEqual(flipped(all, "before_pr"), { ...all, before_pr: false });
  assert.deepEqual(all.before_pr, true);
});
