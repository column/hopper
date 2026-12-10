// Run with `npm test`, which compiles thread.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { shownThread, waitingOnAgent } from "../../.test-out/chat/thread.js";

const asked = { id: "m-1", by: "ben", body: "Why is e2e slow?", at: "2026-12-10T10:00:00Z", queued: true };
const taken = { ...asked, queued: false };
const reply = { id: "y-1", by: "agent", body: "Each test waits 10s.", at: "2026-12-10T10:01:00Z" };

test("Ben's message waits on the agent until the agent takes it", () => {
  assert.equal(waitingOnAgent([asked]), true);
  assert.equal(waitingOnAgent([taken, reply]), false);
  assert.equal(waitingOnAgent([]), false);
});

test("what Ben just sent shows until the daemon lists it", () => {
  assert.deepEqual(
    shownThread([taken, reply], "and the unit job?").map((s) => [s.by, s.body, s.queued]),
    [
      ["ben", "Why is e2e slow?", false],
      ["agent", "Each test waits 10s.", undefined],
      ["ben", "and the unit job?", true],
    ],
  );
  assert.equal(shownThread([asked], "Why is e2e slow?").length, 1);
  assert.equal(shownThread([taken], null).length, 1);
});
