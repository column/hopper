// Run with `npm test`, which compiles updating.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { updateBanner } from "../../../.test-out/components/status/updating.js";

test("a failed update asks for a restart", () => {
  assert.deepEqual(updateBanner({ version: "20261210-1", commit: "8bbb7961234abcd", error: "replace /Users/b/go/bin/hopper: permission denied" }), {
    text: "hopper updated on the box (8bbb796): replace /Users/b/go/bin/hopper: permission denied. Restart hopper up.",
    bad: true,
  });
});

test("an update waiting for a run says it restarts itself", () => {
  assert.deepEqual(updateBanner({ version: "20261212-1", commit: "9271e23abcdef", waiting: true }), {
    text: "hopper updated on the box (9271e23). hopper up restarts into it when the run in flight ends.",
    bad: false,
  });
});

test("no banner while it updates itself or has caught up", () => {
  assert.equal(updateBanner({ version: "20261210-1", commit: "8bbb796" }), null);
  assert.equal(updateBanner({}), null);
  assert.equal(updateBanner(null), null);
});
