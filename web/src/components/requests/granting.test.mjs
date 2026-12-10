// Run with `npm test`, which compiles granting.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { asDuration, lengths, spoken, timeLeft } from "../../../.test-out/components/requests/granting.js";

test("the card offers what was asked, or shorter, never longer", () => {
  assert.deepEqual(lengths(45), [45, 10, 30]);
  assert.deepEqual(lengths(240), [240, 10, 30, 60, 120]);
  assert.deepEqual(lengths(5), [5]);
});

test("lengths read and travel back as hopper up takes them", () => {
  assert.equal(spoken(30), "30 minutes");
  assert.equal(spoken(60), "1 hour");
  assert.equal(spoken(90), "1h 30m");
  assert.equal(asDuration(90), "1h30m");
  assert.equal(asDuration(240), "4h");
  assert.equal(asDuration(75), "1h15m");
  assert.equal(asDuration(5), "5m");
});

test("the strip counts down to the expiry", () => {
  const now = Date.parse("2026-12-09T20:00:00Z");
  assert.equal(timeLeft("2026-12-09T20:09:30Z", now), "9m left");
  assert.equal(timeLeft("2026-12-09T20:30:40Z", now), "30m left", "a 30m grant read with a now 40s old");
  assert.equal(timeLeft("2026-12-09T20:00:40Z", now), "under 1m left");
  assert.equal(timeLeft("2026-12-09T21:30:00Z", now), "1h 30m left");
  assert.equal(timeLeft("2026-12-09T19:59:00Z", now), "ending");
});
