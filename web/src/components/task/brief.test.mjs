// Run with `npm test`, which compiles brief.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { deployRecord, liveText, nextBy, stepsLine } from "../../../.test-out/components/task/brief.js";

const now = Date.parse("2026-12-12T15:00:00");

test("who has Next comes from the task's state", () => {
  assert.equal(nextBy({ kind: "task", state: "needs you", reason: "Review the diff" }), "You");
  assert.equal(nextBy({ kind: "task", state: "working", reason: "" }), "Code agent");
  assert.equal(nextBy({ kind: "plan", state: "working", reason: "" }), "Plan agent");
  assert.equal(nextBy({ kind: "task", state: "waiting", reason: "check on Dec 19" }), "hopper · check on Dec 19");
  assert.equal(nextBy({ kind: "task", state: "waiting", reason: "" }), "hopper");
});

test("Live is the coder's words, or says it is not live before a deploy", () => {
  const deploy = { id: "dply_1", attempt: 1, kind: "deploy", sha: "a1b2c3d4e5", at: "2026-12-12T14:02:00" };
  assert.equal(liveText("Briefs on main", []), "Briefs on main");
  assert.equal(liveText("", []), "Not live yet");
  assert.equal(liveText(undefined, undefined), "Not live yet");
  assert.equal(liveText("", [deploy]), "");
  assert.deepEqual(deployRecord([deploy], now), { kind: "deploy", sha: "a1b2c3d", href: "", when: "2:02 PM" });
  assert.equal(deployRecord([], now), null);
  const ref = "https://github.com/column/hopper/commit/a1b2c3d4e5";
  assert.deepEqual(deployRecord([{ ...deploy, ref }], now), { kind: "deploy", sha: "a1b2c3d", href: ref, when: "2:02 PM" });
  assert.equal(deployRecord([{ ...deploy, ref: "javascript:alert(1)" }], now).href, "");
  assert.deepEqual(deployRecord([{ ...deploy, sha: undefined, kind: "merge" }], now), { kind: "merge", sha: "", href: "", when: "2:02 PM" });
});

test("the todos fold to how many are done, leaving dropped ones out", () => {
  assert.equal(stepsLine([]), "");
  assert.equal(stepsLine([{ state: "dropped" }]), "");
  assert.equal(stepsLine([{ state: "done" }, { state: "in_progress" }, { state: "dropped" }, { state: "not_started" }]), "1 of 3 done");
});
