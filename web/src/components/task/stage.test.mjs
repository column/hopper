// Run with `npm test`, which compiles stage.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { stageChip, statusBesideChip } from "../../../.test-out/components/task/stage.js";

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

test("a stale read says so, and a merged or closed PR ends the line", () => {
  const stale = stageChip(row({ pr: pr({ checked_at: "2026-12-09T11:48:00Z", stale_after: "2026-12-09T11:50:00Z" }) }), now);
  assert.deepEqual([stale.label, stale.tone], ["PR #40242 · CI running · not read for 12m", "warn"]);
  assert.equal(label(row({ stage: "closed", pr: pr({ state: "merged" }) })), "Merged #40242");
  assert.equal(label(row({ stage: "closed", closed_at: "2026-12-09T11:00:00Z" })), "Closed");
  assert.equal(label(row({ pr: pr({ state: "closed" }) })), "PR #40242 closed");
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
  assert.equal(label(row({ stage: "landed", landed_sha: "0123456789abcdef", deployed_at: "2026-12-09T11:00:00Z" })), "Deployed");
  assert.equal(label(row({ stage: "closed", closed_at: "2026-12-09T11:30:00Z", landed_sha: "0123456789abcdef" })), "Landed 0123456");
});
