// Run with `npm test`, which compiles mackeys.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { macKeyBytes } from "../../../.test-out/components/terminal/mackeys.js";

const key = (k, mods = {}) => ({ key: k, metaKey: false, ctrlKey: false, altKey: false, shiftKey: false, ...mods });

test("Cmd+Backspace, Cmd+Left and Cmd+Right send what Ghostty sends", () => {
  assert.equal(macKeyBytes(key("Backspace", { metaKey: true })), "\x15");
  assert.equal(macKeyBytes(key("ArrowLeft", { metaKey: true })), "\x01");
  assert.equal(macKeyBytes(key("ArrowRight", { metaKey: true })), "\x05");
});

test("other keys and extra modifiers are left to xterm and the browser", () => {
  assert.equal(macKeyBytes(key("Backspace")), null);
  assert.equal(macKeyBytes(key("ArrowLeft", { altKey: true })), null);
  assert.equal(macKeyBytes(key("ArrowLeft", { metaKey: true, shiftKey: true })), null);
  assert.equal(macKeyBytes(key("c", { metaKey: true })), null);
  assert.equal(macKeyBytes(key("v", { metaKey: true })), null);
});
