// Run with `npm test`, which compiles stage.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { reviewsText, stageChip, statusBesideChip, statusIcon } from "../../../.test-out/components/task/stage.js";

const now = Date.parse("2026-12-09T12:00:00Z");
const pr = (over = {}) => ({
  number: 40242,
  url: "https://github.com/column/column/pull/40242",
  state: "open",
  ci: "pending",
  mergeable: "clean",
  review: "",
  reviewers: [],
  failing: [],
  checked_at: "2026-12-09T11:59:30Z",
  stale_after: "2026-12-09T12:01:30Z",
  waits: ["ci"],
  ...over,
});
const row = (over = {}) => ({ kind: "task", stage: "pr", requests: [], ...over });
const label = (r) => stageChip(r, now)?.label;

test("the stages before a PR", () => {
  assert.equal(label(row({ stage: "queued" })), "Queued");
  assert.equal(label(row({ stage: "coding" })), "Coding");
  assert.equal(label(row({ stage: "review", loop: { phase: "agent" } })), "In review · agent");
  assert.equal(label(row({ stage: "review", loop: { phase: "ben" } })), "In review · you");
  assert.equal(label(row({ stage: "review" })), "In review · you");
  assert.equal(label(row({ stage: "review", loop: { phase: "ben", waiting_on: "coder" } })), "In review · coder");
  assert.equal(
    label(row({ stage: "review", loop: { phase: "ben", waiting_on: "coder" }, waits: ["dev-server"] })),
    "In review · waiting on a dev server",
  );
  assert.deepEqual(stageChip(row({ pr: undefined, opening_since: "2026-12-09T11:58:00Z" }), now), { label: "Opening the PR", tone: "plain" });
  assert.deepEqual(stageChip(row({ pr: undefined, opening_since: "2026-12-09T11:45:00Z" }), now), { label: "PR not open yet", tone: "warn" });
  assert.equal(label(row({ pr: undefined })), "Opening the PR");
  assert.equal(stageChip(row({ kind: "chat", stage: "" }), now), null);
});

test("a plan's chip is its stage", () => {
  const plan = (stage, over = {}) => row({ kind: "plan", stage, ...over });
  assert.deepEqual(
    ["shaping", "slicing", "filing", "implementing"].map((s) => label(plan(s))),
    ["Shaping", "Slicing", "Filing", "Implementing"],
  );
  assert.deepEqual(stageChip(plan("done"), now), { label: "Done", tone: "good" });
  assert.equal(label(plan("implementing", { closed_at: "2026-12-09T11:00:00Z" })), "Closed");
});

test("an open PR says what it waits on, the most pressing first", () => {
  const chip = stageChip(row({ pr: pr() }), now);
  assert.deepEqual(chip, { label: "PR #40242 · CI running", tone: "plain", href: "https://github.com/column/column/pull/40242" });
  assert.equal(label(row({ pr: pr({ ci: "failing", waits: [], mergeable: "conflict" }) })), "PR #40242 · CI failed");
  assert.equal(label(row({ pr: pr({ ci: "passing", waits: [], mergeable: "conflict" }) })), "PR #40242 · merge conflict");
  assert.equal(label(row({ pr: pr({ ci: "unknown", waits: [] }) })), "PR #40242 · CI unknown: hopper can't read the checks");
  assert.equal(label(row({ pr: pr({ ci: "unknown", waits: ["ci"] }) })), "PR #40242 · CI unknown: hopper can't read the checks");
  assert.equal(label(row({ pr: pr({ ci: "passing", waits: ["reviewers"] }) })), "PR #40242 · waiting on reviewers · CI passed");
  assert.equal(label(row({ pr: pr({ ci: "none", waits: ["reviewers"] }) })), "PR #40242 · waiting on reviewers");
  assert.equal(label(row({ pr: pr({ ci: "failing", waits: ["reviewers"] }) })), "PR #40242 · CI failed");
  assert.equal(label(row({ pr: pr({ ci: "unknown", waits: ["reviewers"] }) })), "PR #40242 · CI unknown: hopper can't read the checks");
  assert.equal(label(row({ pr: pr({ ci: "passing", waits: [], review: "REVIEW_REQUIRED" }) })), "PR #40242 · needs a reviewer · CI passed");
  assert.equal(label(row({ pr: pr({ ci: "passing", waits: [], review: "APPROVED" }) })), "PR #40242 · approved · CI passed");
  assert.equal(label(row({ pr: pr({ ci: "passing", waits: [], review: "CHANGES_REQUESTED" }) })), "PR #40242 · changes requested · CI passed");
  assert.equal(label(row({ pr: pr({ ci: "passing", waits: [] }), requests: [{ type: "merge" }] })), "PR #40242 · ready to merge");
  assert.equal(label(row({ pr: pr({ ci: "passing", waits: ["merge"] }) })), "PR #40242 · merging");
});

test("the chip and the PR section say who approved", () => {
  const ap = (login) => ({ login, state: "APPROVED" });
  const reviews = [ap("alice"), ap("column-reviewbot")];
  assert.equal(label(row({ pr: pr({ ci: "passing", waits: [], review: "APPROVED", reviews }) })), "PR #40242 · approved by alice and column-reviewbot · CI passed");
  assert.equal(label(row({ pr: pr({ ci: "passing", waits: [], review: "APPROVED", reviews: [...reviews, ap("carol")] }) })), "PR #40242 · approved by alice +2 · CI passed");
  assert.equal(label(row({ pr: pr({ ci: "passing", waits: [], reviews: [ap("alice")] }) })), "PR #40242 · approved by alice · CI passed");
  assert.equal(label(row({ pr: pr({ ci: "passing", waits: [], reviews: [ap("alice")] }), requests: [{ type: "merge" }] })), "PR #40242 · ready to merge · approved by alice");
  const changes = [ap("alice"), { login: "bob", state: "CHANGES_REQUESTED" }];
  assert.equal(label(row({ pr: pr({ ci: "none", waits: [], review: "CHANGES_REQUESTED", reviews: changes }) })), "PR #40242 · changes requested by bob");
  assert.deepEqual(reviewsText(pr({ reviews: changes })), ["Approved by alice", "Changes requested by bob"]);
  assert.deepEqual(reviewsText(pr()), ["Not approved yet"]);
  assert.deepEqual(reviewsText(pr({ state: "merged" })), []);
});

test("a stale read says so, and a merged or closed PR ends the line", () => {
  const stale = stageChip(row({ pr: pr({ checked_at: "2026-12-09T11:48:00Z", stale_after: "2026-12-09T11:50:00Z" }) }), now);
  assert.deepEqual([stale.label, stale.tone], ["PR #40242 · CI running · not read for 12m", "warn"]);
  assert.equal(label(row({ stage: "closed", pr: pr({ state: "merged" }) })), "Merged #40242");
  assert.equal(label(row({ stage: "closed", closed_at: "2026-12-09T11:00:00Z" })), "Closed");
  assert.equal(label(row({ pr: pr({ state: "closed" }) })), "PR #40242 closed");
});

test("a merged PR waiting for its prod-live deploy says what the deploy bot said", () => {
  const waiting = row({ step: "shipping", pr: pr({ state: "merged", prod_live: "prod-live: api deployed, worker failed" }) });
  const chip = stageChip(waiting, now);
  assert.deepEqual([chip.label, chip.tone], ["Merged #40242 · prod-live: api deployed, worker failed", "plain"]);
  // Once the deploy is recorded the step is done, and the merge is the line.
  assert.equal(label(row({ step: "done", pr: pr({ state: "merged", prod_live: "prod-live: api deployed" }) })), "Merged #40242");
});

test("the status leaves out what an open PR's chip says", () => {
  const p = pr();
  assert.equal(statusBesideChip(`PR open: ${p.url}. Waiting on CI and review.`, p), "");
  assert.equal(statusBesideChip("- PR is open, CI running\n- Next: answer alice's comment", p), "- Next: answer alice's comment");
  assert.equal(statusBesideChip("PR #40242 open; next: rebase on main", p), "next: rebase on main");
  assert.equal(statusBesideChip("- Renamed x to y", p), "- Renamed x to y");
  assert.equal(statusBesideChip("PR open but blocked on a production rollout, do not merge yet.", p), "PR open but blocked on a production rollout, do not merge yet.");
  assert.equal(statusBesideChip(`Opened ${p.url} after fixing the flaky test.`, p), `Opened ${p.url} after fixing the flaky test.`);
  assert.equal(statusBesideChip(`PR open: ${p.url}.`, undefined), `PR open: ${p.url}.`);
  assert.equal(statusBesideChip(`PR open: ${p.url}.`, pr({ state: "merged" })), `PR open: ${p.url}.`);
});

test("a repo that lands on main shows the landed commit, then the deploy", () => {
  assert.equal(label(row({ stage: "landing" })), "Landing");
  const landed = stageChip(row({ stage: "landed", landed_sha: "0123456789abcdef0123456789abcdef01234567" }), now);
  assert.deepEqual(landed, { label: "Landed 0123456", tone: "good" });
  assert.equal(label(row({ stage: "landed", landed_sha: "0123456789abcdef", ship_attempt: 1, deploys: [{ id: "d", attempt: 1, kind: "deploy", at: "" }] })), "Deployed");
  assert.equal(label(row({ stage: "closed", closed_at: "2026-12-09T11:30:00Z", landed_sha: "0123456789abcdef" })), "Landed 0123456");
});

test("the queue's icon stands for the chip", () => {
  const icon = (r) => { const i = statusIcon(r, now); return [i.glyph, i.tone]; };
  assert.deepEqual(icon(row({ kind: "chat", stage: "" })), ["chat", "plain"]);
  assert.deepEqual(icon(row({ kind: "plan", stage: "done" })), ["plan", "good"]);
  assert.deepEqual(icon(row({ stage: "queued" })), ["queued", "plain"]);
  assert.deepEqual(icon(row({ stage: "coding" })), ["coding", "plain"]);
  assert.deepEqual(icon(row({ stage: "review" })), ["review", "plain"]);
  assert.deepEqual(icon(row({ pr: pr({ ci: "failing", waits: [] }) })), ["pr", "bad"]);
  assert.deepEqual(icon(row({ stage: "closed", pr: pr({ state: "merged" }) })), ["merged", "good"]);
  assert.deepEqual(icon(row({ stage: "rollout", pr: pr({ state: "merged" }) })), ["pr", "plain"]);
  assert.equal(statusIcon(row({ stage: "rollout", pr: pr({ state: "merged" }) }), now).label, "Merged #40242 · rolling out");
  assert.deepEqual(icon(row({ stage: "landing", landed_sha: "abcdef1234" })), ["landed", "good"]);
  assert.equal(statusIcon(row({ pr: pr({ ci: "passing", waits: [], review: "APPROVED", reviews: [{ login: "alice", state: "APPROVED" }] }) }), now).label, "PR #40242 · approved by alice · CI passed");
});

test("a ticket validating its checks says so, and a failed check first", () => {
  const landed = row({ stage: "landed", landed_sha: "abc1234", step: "validating" });
  assert.deepEqual(stageChip({ ...landed, checks: [{ state: "running" }] }, now), { label: "Validating", tone: "plain" });
  assert.deepEqual(stageChip({ ...landed, checks: [{ state: "passed" }, { state: "failed" }] }, now), { label: "Check failed", tone: "bad" });
});
