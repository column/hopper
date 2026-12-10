// Run with `npm test`, which compiles tabs.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { cycle } from "../../../.test-out/components/terminal/tabs.js";

const tabs = [{ id: "ask" }, { id: "coder" }, { id: "shell" }];

test("] and [ move one tab and wrap at either end", () => {
  assert.equal(cycle(tabs, "ask", 1), "coder");
  assert.equal(cycle(tabs, "shell", 1), "ask");
  assert.equal(cycle(tabs, "ask", -1), "shell");
  assert.equal(cycle(tabs, "coder", -1), "ask");
});

test("a tab that is gone counts as the first", () => {
  assert.equal(cycle(tabs, "reviewer", 1), "coder");
  assert.equal(cycle([], "ask", 1), "ask");
});
