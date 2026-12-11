// Run with `npm test`, which compiles badge.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { showBadge } from "../../.test-out/lib/badge.js";

function badger() {
  const calls = [];
  return {
    calls,
    setAppBadge: async (n) => void calls.push(["set", n]),
    clearAppBadge: async () => void calls.push(["clear"]),
  };
}

test("the badge shows the count, and clears at zero", async () => {
  const b = badger();
  assert.equal(await showBadge(b, 3), true);
  assert.equal(await showBadge(b, 0), true);
  assert.deepEqual(b.calls, [["set", 3], ["clear"]]);
});

test("a browser without badges is left alone", async () => {
  assert.equal(await showBadge({}, 2), false);
});

test("a refused badge does not throw", async () => {
  const refuse = async () => {
    throw new Error("NotAllowedError");
  };
  assert.equal(await showBadge({ setAppBadge: refuse, clearAppBadge: refuse }, 1), false);
});
