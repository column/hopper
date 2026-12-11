// Run with `npm test`, which compiles parents.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { chatTitle, fileBlocked, firstParent, planBlocked, promotion, repoKey, tracked } from "../../.test-out/chat/parents.js";

const issue = { id: "p1", ticket: "ENG-1", title: "Phase 1", kind: "issue" };
const project = { id: "p2", title: "Hopper", kind: "project" };
const gone = { id: "p3", ticket: "ENG-3", title: "Old", kind: "issue", untracked_at: "2026-12-01T00:00:00Z" };

test("only tracked parents are offered", () => {
  assert.deepEqual(tracked([issue, gone, project]).map((p) => p.id), ["p1", "p2"]);
});

test("a form starts on the selected task's parent, else the first", () => {
  assert.equal(firstParent([issue, project], { parent_id: "p2" }), "p2");
  assert.equal(firstParent([issue, project], { parent_id: "p3" }), "p1");
  assert.equal(firstParent([issue, project], null), "p1");
  assert.equal(firstParent([], null), "");
});

test("a promotion goes under an issue by ticket, into a project by title", () => {
  assert.deepEqual(promotion("Fix it", issue), { title: "Fix it", parent: "ENG-1" });
  assert.deepEqual(promotion("Fix it", project), { title: "Fix it", project: "Hopper" });
});

test("an unnamed chat starts its ticket title empty", () => {
  assert.equal(chatTitle({ title: "New chat" }), "");
  assert.equal(chatTitle({ title: "Flaky CI" }), "Flaky CI");
});

test("the new-task form says why it can't file", () => {
  assert.equal(fileBlocked("Fix it", "p-1", "column"), "");
  assert.equal(fileBlocked("  ", "p-1", "column"), "Write a title first");
  assert.equal(fileBlocked("Fix it", "p-1", ""), "Pick a repo");
  assert.match(fileBlocked("Fix it", "", "column"), /^No tracked parent to file under/);
  assert.match(fileBlocked("Fix it", "", "", "Linear is down"), /Linear is down/);
});

test("the new-plan form says why it can't start, and needs no repo", () => {
  assert.equal(planBlocked("Widgets", "Plan them", "p-1"), "");
  assert.equal(planBlocked(" ", "Plan them", "p-1"), "Write a title first");
  assert.equal(planBlocked("Widgets", "  ", "p-1"), "Say what the plan is for");
  assert.match(planBlocked("Widgets", "Plan them", ""), /^No tracked parent or project/);
  assert.match(planBlocked("Widgets", "Plan them", "", "Linear is down"), /Linear is down/);
});

test("the new-chat picker keys the first nine repos 1 to 9", () => {
  assert.equal(repoKey(0), "1");
  assert.equal(repoKey(8), "9");
  assert.equal(repoKey(9), "");
});
