import type { PRView, Row } from "../../api/client";

export type ChipTone = "plain" | "good" | "warn" | "bad";

// Chip is where a task is in its life: its stage, and for a PR, what the PR
// waits on. href opens the PR.
export interface Chip {
  label: string;
  tone: ChipTone;
  href?: string;
}

const minute = 60_000;

// openingGrace is how long the coder has to open the PR after Ben approves
// before the chip warns that it is not open.
const openingGrace = 10 * minute;

// stageChip is the task's chip, from what hopper already holds: the stage,
// the stored PR and the PR waits. A chat has none.
export function stageChip(row: Row, now: number): Chip | null {
  if (row.kind === "chat") return null;
  const pr = row.pr;
  if (pr?.state === "merged") return { label: `Merged #${pr.number}`, tone: "good", href: pr.url };
  if (row.closed_at || row.stage === "closed") return { label: "Closed", tone: "plain" };
  switch (row.stage) {
    case "queued":
      return { label: "Queued", tone: "plain" };
    case "coding":
      return { label: "Coding", tone: "plain" };
    case "review":
      return { label: `In review · ${reviewParty(row)}`, tone: "plain" };
    case "pr":
      if (!pr || pr.number === 0) return opening(row, now);
      return prChip(pr, row.requests.some((r) => r.type === "merge"), now);
    case "landing":
      return { label: "Landing", tone: "plain" };
  }
  return null;
}

// reviewParty is whose move it is in the review: the agents', the coder's
// once Ben has sent it comments, or Ben's.
function reviewParty(row: Row): string {
  if (row.loop?.phase === "agent") return "agent";
  if (row.loop?.waiting_on === "coder") return "coder";
  return "you";
}

// opening is the chip between Ben's approval and the PR showing up: neutral
// while the coder is opening it, a warning once that has taken a while.
function opening(row: Row, now: number): Chip {
  const since = Date.parse(row.since);
  if (Number.isNaN(since) || now - since < openingGrace) return { label: "Opening the PR", tone: "plain" };
  return { label: "PR not open yet", tone: "warn" };
}

function prChip(pr: PRView, mergeCard: boolean, now: number): Chip {
  const name = `PR #${pr.number}`;
  if (pr.state === "closed") return { label: `${name} closed`, tone: "warn", href: pr.url };
  const [sub, tone] = prSub(pr, mergeCard);
  const parts = [name, sub];
  const stale = Date.parse(pr.stale_after);
  if (now > stale) parts.push(`not read for ${Math.round((now - Date.parse(pr.checked_at)) / minute)}m`);
  return { label: parts.join(" · "), tone: now > stale && tone !== "bad" ? "warn" : tone, href: pr.url };
}

// prSub is what an open PR waits on, the most pressing first: what is broken,
// then what is running, then who has to act. It is ready to merge once hopper
// raised a merge card, which it does only when GitHub says the PR can merge.
function prSub(pr: PRView, mergeCard: boolean): [string, ChipTone] {
  const waits = new Set(pr.waits);
  if (pr.ci === "failing") return ["CI failed", "bad"];
  if (pr.mergeable === "conflict") return ["merge conflict", "bad"];
  if (waits.has("merge")) return ["merging", "plain"];
  if (pr.ci === "pending" || waits.has("ci")) return ["CI running", "plain"];
  if (pr.review === "CHANGES_REQUESTED") return ["changes requested", "bad"];
  if (mergeCard) return ["ready to merge", "good"];
  if (waits.has("reviewers")) return ["waiting on reviewers", "plain"];
  if (pr.review === "APPROVED") return ["approved", "good"];
  if (pr.review === "REVIEW_REQUIRED") return ["needs a reviewer", "warn"];
  if (pr.ci === "passing") return ["CI passed", "plain"];
  return ["open", "plain"];
}

// statusBesideChip is the brief's status without what an open PR's chip
// already says: that the PR is open, its link, and that it waits on CI or
// review. What is left is the status; nothing left hides it.
export function statusBesideChip(status: string, pr: PRView | undefined): string {
  if (!status || !pr || pr.number === 0 || pr.state !== "open") return status;
  return status
    .split("\n")
    .map((line) => {
      const bullet = /^\s*[-*]\s+/.exec(line)?.[0] ?? "";
      const kept = line
        .slice(bullet.length)
        .split(/(?<=[.;])\s+/)
        .filter((s) => s.trim() && !restatesPR(s, pr.url));
      return kept.length > 0 ? bullet + kept.join(" ") : "";
    })
    .filter((line) => line.trim())
    .join("\n");
}

function restatesPR(sentence: string, url: string): boolean {
  const s = sentence.trim();
  return s.includes(url) || /^(the\s+)?PR\b[^.;]*\bopen(ed)?\b/i.test(s) || /^wait(ing)?\s+(on|for)\s+(CI|checks|reviews?|reviewers)\b/i.test(s);
}
