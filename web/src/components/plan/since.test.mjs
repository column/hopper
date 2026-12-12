// Run with `npm test`, which compiles since.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { decidedSince, hopperLine, lookDue, lookInterval, lookShown, planDocs, sinceLooked, sinceSummary, visitAnchor } from "../../../.test-out/components/plan/since.js";

const ev = (seq, kind, ticket = "ENG-1", text = "") => ({ seq, kind, ticket, task_id: "t", at: "2026-12-12T10:00:00Z", text });

test("since you last looked keeps what came after the anchor, grouped by kind", () => {
  const recent = [ev(9, "done", "ENG-2"), ev(8, "validated"), ev(7, "shipped", "ENG-2"), ev(5, "failed"), ev(3, "shipped", "ENG-1")];
  const groups = sinceLooked(recent, { seq: 4 });
  assert.deepEqual(
    groups.map((g) => [g.kind, g.events.map((e) => e.seq)]),
    [
      ["shipped", [7]],
      ["validated", [8]],
      ["failed", [5]],
      ["done", [9]],
    ],
  );
  assert.equal(sinceSummary(groups, 4), "shipped ENG-2 · validated 1 · failed 1 · done ENG-2 · decided 4");
  assert.deepEqual(sinceLooked(recent, { seq: 9 }), []);
  assert.equal(sinceSummary([], 0), "");
});

test("decided for you since the anchor is by the event that recorded it, not the clock", () => {
  // The snapshot shown was seq 100; auto mode answered at seq 101 before the
  // page's post of 100 landed, so the look's time is after the decision's.
  const decided = [
    { seq: 101, at: "2026-12-12T10:00:00Z" },
    { seq: 90, at: "2026-12-12T09:00:00Z" },
  ];
  const anchor = { seq: 100, at: "2026-12-12T10:00:05Z" };
  assert.deepEqual(decidedSince(decided, anchor).map((d) => d.seq), [101]);
  assert.equal(decidedSince(decided, { seq: 0 }).length, 2);
});

test("a look is recorded at once on a visit, then only for something new and at most every 30s", () => {
  const recent = [ev(12, "shipped")];
  assert.equal(lookDue(10, recent, null, 1000, true), 0);
  assert.equal(lookDue(10, recent, null, 1000, false), null, "a hidden tab records nothing");
  const last = { seq: 10, at: 1000 };
  assert.equal(lookDue(11, [ev(9, "shipped")], last, 2000, true), null, "nothing new for the section");
  assert.equal(lookDue(13, recent, last, 2000, true), lookInterval - 1000);
  assert.equal(lookDue(13, recent, last, 1000 + lookInterval, true), 0);
  assert.equal(lookDue(10, recent, last, 99999, true), null, "an older snapshot");
});

test("a visible refresh that shows only a new decision is recorded too", () => {
  const last = { seq: 10, at: 1000 };
  const shown = [ev(5, "shipped"), { seq: 11, at: "2026-12-12T10:00:00Z" }];
  assert.equal(lookDue(11, shown, last, 1000 + lookInterval, true), 0);
});

test("the anchor comes from a snapshot fetched on this visit, then stays", () => {
  const openedAt = 5000;
  const cached = { looked_seq: 50, looked_at: "2026-12-12T09:00:00Z" };
  const fresh = { looked_seq: 80, looked_at: "2026-12-12T10:00:00Z" };
  // Reopening with a warm cache from before the last visit's look: wait.
  assert.equal(visitAnchor(null, cached, 4000, openedAt), null);
  const anchor = visitAnchor(null, fresh, 5200, openedAt);
  assert.deepEqual(anchor, { seq: 80, at: "2026-12-12T10:00:00Z" });
  // A later refresh after this visit's own look keeps the visit's anchor.
  assert.equal(visitAnchor(anchor, { looked_seq: 95, looked_at: "2026-12-12T10:01:00Z" }, 9000, openedAt), anchor);
});

test("the plan doc's revisions are its other docs with its title, newest first", () => {
  const d = (id, title, created_at, kind = "markdown") => ({ id, title, created_at, kind, task_id: "p", round: 0 });
  const docs = [d("a", "Plan", "2026-12-01T00:00:00Z"), d("c", "Plan", "2026-12-03T00:00:00Z"), d("b", "Plan", "2026-12-02T00:00:00Z"), d("t", "Tickets", "2026-12-04T00:00:00Z"), d("i", "Plan", "2026-12-05T00:00:00Z", "image")];
  assert.deepEqual(planDocs({ doc_id: "c" }, docs).map((x) => x.id), ["c", "b", "a"]);
  assert.deepEqual(planDocs({ doc_id: "gone" }, docs), []);
});

test("hopper's message shows as its first sentence, after the skill it names", () => {
  assert.equal(hopperLine({ body: "Under ENG-1, ENG-2 is done or was dropped. Still open: ENG-3." }), "Under ENG-1, ENG-2 is done or was dropped.");
  assert.equal(hopperLine({ body: "Use the `plan` skill for ENG-1 (Plans first). Follow that skill exactly.\n\nThis is a plan task. More." }), "This is a plan task.");
  assert.equal(hopperLine({ body: "Under ENG-1, checks of ENG-2 finished on its land of abc, attempt 1, Jan 2 15:04:\n\n- c1 passed" }), "Under ENG-1, checks of ENG-2 finished on its land of abc, attempt 1, Jan 2 15:04:");
});

test("a cached snapshot ahead of the saved look is never recorded while the fresh one is in flight", () => {
  // Saved look 50; the cache from an earlier visit holds a deploy at 70.
  const openedAt = 5000;
  const cached = { seq: 70, plan: { looked_seq: 50, looked_at: "2026-12-12T09:00:00Z" }, fetchedAt: 4000 };
  const anchor = visitAnchor(null, cached.plan, cached.fetchedAt, openedAt);
  assert.equal(anchor, null, "no anchor from the cache");
  assert.equal(lookShown(anchor, cached.fetchedAt, openedAt), false, "so no look is recorded");
  // The fresh GET returns the saved look still at 50: the deploy at 70 is
  // new for the section, and only now may the page record 70.
  const fresh = visitAnchor(null, { looked_seq: 50, looked_at: "2026-12-12T09:00:00Z" }, 5100, openedAt);
  assert.deepEqual(sinceLooked([ev(70, "shipped")], fresh).map((g) => g.kind), ["shipped"]);
  assert.equal(lookShown(fresh, 5100, openedAt), true);
  assert.equal(lookShown(fresh, 4000, openedAt), false, "nor for a cached snapshot once anchored");
});
