// Run with `npm test`, which compiles nocard.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { noCardNote, noteKey } from "../../../.test-out/components/queue/nocard.js";

const row = (extra = {}) => ({ id: "task_1", kind: "chat", title: "t", state: "needs you", reason: "Slim down the settings page?", requests: [], ...extra });
const q = { id: "rqst_1", type: "question", created_at: "2026-12-11T04:48:09Z" };

test("a task with a card to answer is not reported", () => {
  assert.equal(noCardNote(row({ requests: [q] }), new Set(), 7, 10), null);
  assert.equal(noCardNote(row({ state: "working" }), new Set(), 7, 10), null);
});

test("a card taken as answered is named, beside the view it came from", () => {
  const n = noCardNote(row({ requests: [q] }), new Set(["rqst_1"]), 7, 1234.4);
  assert.deepEqual(n.fields, { kind: "chat", reason: "Slim down the settings page?", requests: "rqst_1", taken_as_answered: "rqst_1", view_seq: "7", view_age_ms: "1234" });
});

test("a view with no card says so", () => {
  const n = noCardNote(row(), new Set(), 7, 10);
  assert.equal(n.fields.requests, "");
  assert.equal(n.fields.taken_as_answered, "");
  assert.notEqual(noteKey(n), noteKey(noCardNote(row({ reason: "All done" }), new Set(), 8, 10)));
});
