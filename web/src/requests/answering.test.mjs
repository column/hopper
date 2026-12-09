// Run with `npm test`, which compiles answering.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { questionHint, takesText } from "../../.test-out/requests/answering.js";

test("an agent's question takes text", () => {
  const q = { text: "Tabs?", options: ["Tabs", "Spaces"] };
  assert.equal(takesText(q), true);
  assert.equal(questionHint(q), "1–2 choose · t write an answer");
});

test("a daemon question with an action takes an option only", () => {
  const q = { text: "Could not start ENG-1: boom", options: ["Retry", "Leave it"], action: "start_failed" };
  assert.equal(takesText(q), false);
  assert.equal(questionHint(q), "1–2 choose");
});
