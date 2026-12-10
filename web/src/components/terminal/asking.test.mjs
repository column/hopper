// Run with `npm test`, which compiles asking.ts and markdown.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import {
  askKey,
  firstLine,
  move,
  moveKey,
  newestFirst,
  questionToSend,
  rowState,
  selected,
  sentQuestion,
  unread,
  waitingCount,
  waitingText,
} from "../../../.test-out/components/terminal/asking.js";
import { parseInline, splitBlocks } from "../../../.test-out/review/markdown.js";

const q = (id, state, extra = {}) => ({ id, text: `Question ${id}?`, asked_at: "2026-12-09T12:00:00Z", state, reminded: false, ...extra });

test("a row says waiting, reminded or answered", () => {
  assert.equal(rowState(q("q-1", "queued")), "waiting");
  assert.equal(rowState(q("q-1", "asked")), "waiting");
  assert.equal(rowState(q("q-1", "asked", { reminded: true })), "reminded");
  assert.equal(rowState(q("q-1", "answered", { reminded: true, answer: "Yes." })), "answered");
});

test("a question without an answer says it waits for the agent", () => {
  assert.equal(waitingText(q("q-1", "asked")), "Waiting for the agent");
  assert.equal(waitingText(q("q-1", "asked", { reminded: true })), "Waiting for the agent; hopper reminded it once");
  assert.match(waitingText(q("q-1", "queued")), /^Waiting for the agent; it reads the question when its turn ends/);
  assert.equal(waitingText(q("q-1", "answered", { answer: "Because." })), "");
  assert.equal(waitingCount([q("q-1", "queued"), q("q-2", "asked"), q("q-3", "answered")]), 2);
});

test("a row shows the question's first line, cut short", () => {
  assert.equal(firstLine("\n  Why the cache?  \nMore detail"), "Why the cache?");
  assert.equal(firstLine("x".repeat(100), 10), "xxxxxxxxx…");
});

test("the list is newest first and j/k move the selection within it", () => {
  const list = newestFirst([q("q-1", "answered"), q("q-2", "asked"), q("q-3", "queued")]);
  assert.deepEqual(list.map((x) => x.id), ["q-3", "q-2", "q-1"]);
  assert.equal(selected(list, null).id, "q-3");
  assert.equal(selected(list, "q-gone").id, "q-3");
  assert.equal(selected(list, "q-1").id, "q-1");
  assert.equal(moveKey("j"), 1);
  assert.equal(moveKey("ArrowDown"), 1);
  assert.equal(moveKey("k"), -1);
  assert.equal(moveKey("ArrowUp"), -1);
  assert.equal(moveKey("x"), 0);
  assert.equal(move(list, "q-3", 1), "q-2");
  assert.equal(move(list, "q-1", 1), "q-1");
  assert.equal(move(list, "q-3", -1), "q-3");
  assert.equal(move(list, undefined, 1), "q-2");
  assert.equal(move([], undefined, 1), undefined);
});

test("an answer is unread until Ben opens it", () => {
  const seen = new Set(["q-1"]);
  assert.equal(unread(q("q-1", "answered"), seen), false);
  assert.equal(unread(q("q-2", "answered"), seen), true);
  assert.equal(unread(q("q-3", "asked"), seen), false);
});

test("the question Ben sent is the new one with his text", () => {
  const before = new Set(["q-1"]);
  const list = [q("q-2", "queued", { text: "Why?" }), q("q-1", "answered", { text: "Why?" })];
  assert.equal(sentQuestion(list, before, "Why?").id, "q-2");
  assert.equal(sentQuestion(list, new Set(["q-1", "q-2"]), "Why?"), undefined);
});

test("Enter sends, Shift+Enter is a new line, Escape leaves the box", () => {
  assert.equal(askKey({ key: "Enter", shiftKey: false, isComposing: false }), "send");
  assert.equal(askKey({ key: "Enter", shiftKey: true, isComposing: false }), null);
  assert.equal(askKey({ key: "Enter", shiftKey: false, isComposing: true }), null);
  assert.equal(askKey({ key: "Escape", shiftKey: false, isComposing: false }), "leave");
  assert.equal(askKey({ key: "a", shiftKey: false, isComposing: false }), null);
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
