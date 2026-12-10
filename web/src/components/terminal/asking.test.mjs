// Run with `npm test`, which compiles asking.ts and markdown.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { askKey, questionToSend, waitingCount, waitingText } from "../../../.test-out/components/terminal/asking.js";
import { parseInline, splitBlocks } from "../../../.test-out/review/markdown.js";

const q = (state, extra = {}) => ({ id: "q-1", text: "Why?", asked_at: "2026-12-09T12:00:00Z", state, ...extra });

test("a question without an answer says it waits for the agent", () => {
  assert.equal(waitingText(q("asked")), "Waiting for the agent");
  assert.match(waitingText(q("queued")), /^Waiting for the agent; it reads the question when its turn ends/);
  assert.equal(waitingText(q("answered", { answer: "Because." })), "");
  assert.equal(waitingCount([q("queued"), q("asked"), q("answered")]), 2);
});

test("Enter sends, Shift+Enter is a new line, Escape leaves the box", () => {
  assert.equal(askKey({ key: "Enter", shiftKey: false, isComposing: false }), "send");
  assert.equal(askKey({ key: "Enter", shiftKey: true, isComposing: false }), null);
  assert.equal(askKey({ key: "Enter", shiftKey: false, isComposing: true }), null);
  assert.equal(askKey({ key: "Escape", shiftKey: false, isComposing: false }), "leave");
  assert.equal(askKey({ key: "a", shiftKey: false, isComposing: false }), null);
});

test("only a question with text is sent, trimmed", () => {
  assert.equal(questionToSend("  \n "), null);
  assert.equal(questionToSend("  Why the cache?\n"), "Why the cache?");
});

test("an answer renders as markdown blocks, and raw HTML in it stays text", () => {
  const answer = "The bucket is in **us-west-2**.\n\n- See [the console](https://example.com)\n- <img src=x onerror=alert(1)>\n\n```\naws s3 ls\n```";
  assert.deepEqual(
    splitBlocks(answer).map((b) => b.kind),
    ["paragraph", "item", "item", "code"],
  );
  const [, , html] = splitBlocks(answer);
  assert.deepEqual(parseInline(html.text), [{ kind: "text", text: "<img src=x onerror=alert(1)>" }]);
  assert.deepEqual(parseInline("[x](javascript:alert(1))"), [{ kind: "text", text: "[x](javascript:alert(1))" }]);
});
