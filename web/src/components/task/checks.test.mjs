// Run with `npm test`, which compiles checks.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { atText, checkLine, checksSummary, dueLine, evidenceLines, pendingLine, waitingDue } from "../../../.test-out/components/task/checks.js";

const hour = 3_600_000_000_000;
const now = Date.parse("2026-12-12T12:00:00");
const check = (over = {}) => ({ id: "chck_1", what: "the page loads", offset: 0, state: "waiting", created_at: "2026-12-12T09:00:00", ...over });

test("a check's offset reads as hopper validate add takes it", () => {
  assert.equal(atText(0), "deploy+0");
  assert.equal(atText(30 * 60_000_000_000), "deploy+30m");
  assert.equal(atText(2 * hour), "deploy+2h");
  assert.equal(atText(7 * 24 * hour), "deploy+7d");
});

test("a check's line says its state and when", () => {
  assert.equal(checkLine(check(), now), "Waiting · deploy+0, after the deploy");
  assert.equal(checkLine(check({ offset: 7 * 24 * hour, due_at: "2026-12-19T10:00:00" }), now), "Waiting · due Dec 19, 10:00 AM");
  assert.equal(checkLine(check({ state: "running", due_at: "2026-12-12T10:00:00" }), now), "Running · due 10:00 AM");
  assert.equal(checkLine(check({ state: "passed", decided_at: "2026-12-12T11:00:00" }), now), "Passed · 11:00 AM");
  assert.equal(checkLine(check({ state: "failed", decided_at: "2026-12-12T11:00:00" }), now), "Failed · your call · 11:00 AM");
  assert.equal(checkLine(check({ state: "failed", due_at: "2026-12-12T10:00:00" }), now), "Failed · your call · due 10:00 AM");
  assert.equal(checkLine(check({ state: "sent_back", decided_at: "2026-12-11T11:00:00" }), now), "Failed · sent back · Dec 11, 11:00 AM");
});

test("the heading counts the open checks", () => {
  assert.equal(checksSummary([check(), check({ state: "passed" })]), "Checks · 1 of 2 open");
  assert.equal(checksSummary([check({ state: "passed" })]), "Checks");
});

test("a done ticket's due line counts its later checks and says when", () => {
  assert.equal(dueLine([], now), "");
  assert.equal(dueLine(["2026-12-19T10:00:00"], now), "1 check on Dec 19");
  assert.equal(dueLine(["2026-12-12T15:00:00"], now), "1 check at 3:00 PM");
  assert.equal(dueLine(["2026-12-19T10:00:00", "2027-01-02T10:00:00"], now), "2 checks, last on Jan 2, 2027");
  assert.equal(pendingLine(["2026-12-19T10:00:00", "2026-12-30T10:00:00"], now), "2 checks pending, last on Dec 30");
  assert.equal(pendingLine(["2026-12-19T10:00:00"], now), "1 check pending, on Dec 19");
});

test("only the checks waiting with a time are due", () => {
  const due = waitingDue([
    check({ due_at: "2026-12-19T10:00:00" }),
    check(),
    check({ state: "passed", due_at: "2026-12-12T10:00:00" }),
  ]);
  assert.deepEqual(due, ["2026-12-19T10:00:00"]);
});

test("a check's evidence folds to its first line", () => {
  assert.deepEqual(evidenceLines(undefined), { first: "", more: false });
  assert.deepEqual(evidenceLines("curl -s :8080 → 200"), { first: "curl -s :8080 → 200", more: false });
  assert.deepEqual(evidenceLines("\n  ran it\n\nsaw ok\n"), { first: "ran it", more: true });
});
