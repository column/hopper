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
      return { label: row.loop?.phase === "agent" ? "In review · agent" : "In review · you", tone: "plain" };
    case "pr":
      return prChip(pr, row.requests.some((r) => r.type === "merge"), now);
    case "landing":
      return { label: "Landing", tone: "plain" };
  }
  return null;
}

function prChip(pr: PRView | undefined, mergeCard: boolean, now: number): Chip {
  if (!pr || pr.number === 0) return { label: "PR not open yet", tone: "warn" };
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
