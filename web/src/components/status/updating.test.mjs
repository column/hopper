// Run with `npm test`, which compiles updating.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { updateText } from "../../../.test-out/components/status/updating.js";

test("the banner shows only when hopper up could not update itself", () => {
  assert.equal(
    updateText({ version: "20261210-1", commit: "8bbb7961234abcd", error: "replace /Users/b/go/bin/hopper: permission denied" }),
    "hopper updated on the box (8bbb796): replace /Users/b/go/bin/hopper: permission denied. Restart hopper up.",
  );
  assert.equal(updateText({ version: "20261210-1", commit: "8bbb796" }), null);
  assert.equal(updateText({}), null);
  assert.equal(updateText(null), null);
});
