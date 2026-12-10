// Run with `npm test`, which compiles keytiers.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { bubblePhase, capturePhase, dispatch, register } from "../../.test-out/lib/keytiers.js";

// press offers a key the way the page does: the capture phase, then the bubble.
function press(key, target = { tagName: "BODY" }, keyboardFocus = null) {
  const e = { key, target, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; } };
  dispatch(e, capturePhase, keyboardFocus);
  dispatch(e, bubblePhase, keyboardFocus);
  return e;
}

// on registers a handler that records the keys it gets and uses those in uses.
function on(tier, name, uses, log) {
  return register(tier, { current: (e) => { log.push(`${name}:${e.key}`); return uses.includes(e.key); } });
}

test("a fallback sees a key only when no other handler used it", () => {
  const log = [];
  const off = [on("fallback", "queue", ["c", "n"], log), on("normal", "card", ["c"], log)];
  press("c");
  press("n");
  off.forEach((f) => f());
  assert.deepEqual(log, ["card:c", "card:n", "queue:n"]);
});

test("first handlers run before normal ones, whenever they mounted", () => {
  const log = [];
  const off = [on("normal", "early", ["x"], log), on("first", "late", ["x"], log)];
  assert.ok(press("x").defaultPrevented);
  off.forEach((f) => f());
  assert.deepEqual(log, ["late:x"]);
});

test("while a modal is mounted, only modal handlers see keys", () => {
  const log = [];
  const off = [on("first", "first", [], log), on("normal", "skip", ["s"], log), on("fallback", "queue", ["s"], log)];
  const modal = on("modal", "confirm", ["Escape"], log);
  const e = press("s");
  assert.equal(e.defaultPrevented, false);
  press("Escape");
  modal();
  press("s");
  off.forEach((f) => f());
  assert.deepEqual(log, ["confirm:s", "confirm:Escape", "first:s", "skip:s"]);
});

test("only the newest modal sees keys, even ones it leaves", () => {
  const log = [];
  const confirm = on("modal", "confirm", ["Escape", "Enter"], log);
  const lightbox = on("modal", "lightbox", ["Escape"], log);
  press("Enter");
  press("Escape");
  lightbox();
  press("Escape");
  confirm();
  assert.deepEqual(log, ["lightbox:Enter", "lightbox:Escape", "confirm:Escape"]);
});

test("keys typed into a text box or held with a modifier are left alone", () => {
  const log = [];
  const off = on("normal", "any", ["c"], log);
  press("c", { tagName: "TEXTAREA" });
  const e = { key: "c", metaKey: true, target: { tagName: "BODY" }, preventDefault() {} };
  dispatch(e, bubblePhase);
  off();
  assert.deepEqual(log, []);
});

test("keys typed in an open kit select stay with it", () => {
  const log = [];
  const off = on("fallback", "page", ["n"], log);
  const inside = (role) => ({ tagName: "DIV", closest: (sel) => (sel.includes(`"${role}"`) ? {} : null) });
  press("n", inside("listbox"));
  press("n", inside("combobox"));
  press("n", { tagName: "DIV", closest: () => null });
  off();
  assert.deepEqual(log, ["page:n"]);
});

test("enter on a button or link reached by keyboard presses it, not a shortcut", () => {
  const log = [];
  const off = on("normal", "card", ["Enter"], log);
  const tabbed = { tagName: "BUTTON" };
  const link = { tagName: "A" };
  press("Enter", tabbed, tabbed);
  press("Enter", link, link);
  press("Enter", { tagName: "BUTTON" }, tabbed);
  press("Enter");
  off();
  assert.deepEqual(log, ["card:Enter", "card:Enter"]);
});

test("a removed handler sees no more keys", () => {
  const log = [];
  on("normal", "gone", ["c"], log)();
  press("c");
  assert.deepEqual(log, []);
});
