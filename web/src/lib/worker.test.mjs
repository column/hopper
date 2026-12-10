// Run with `npm test`, which compiles worker.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { registerWorker } from "../../.test-out/lib/worker.js";

test("the service worker registers at the root with no cached worker script", async () => {
  const calls = [];
  const ok = await registerWorker({
    register: async (url, options) => {
      calls.push([url, options]);
      return {};
    },
  });
  assert.equal(ok, true);
  assert.deepEqual(calls, [["/sw.js", { scope: "/", updateViaCache: "none" }]]);
});

test("a page without service workers still loads", async () => {
  assert.equal(await registerWorker(undefined), false);
});

test("a refused registration does not throw", async () => {
  const warn = console.warn;
  console.warn = () => {};
  try {
    assert.equal(await registerWorker({ register: () => Promise.reject(new Error("SecurityError")) }), false);
  } finally {
    console.warn = warn;
  }
});
