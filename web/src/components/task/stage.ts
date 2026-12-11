import type { PRView, Row } from "../../api/client";

export type ChipTone = "plain" | "good" | "warn" | "bad";

// Chip is where a task is in its life: its stage, and for a PR, what the PR
// waits on. href opens the PR or the landed commit.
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
// the stored PR and the PR waits. A chat has none; a plan's is its stage.
export function stageChip(row: Row, now: number): Chip | null {
  if (row.kind === "chat") return null;
  if (row.kind === "plan") return planChip(row);
  const pr = row.pr;
  if (pr?.state === "merged") return { label: `Merged #${pr.number}`, tone: "good", href: pr.url };
  if (row.landed_sha) return { label: row.deployed_at ? "Deployed" : `Landed ${row.landed_sha.slice(0, 7)}`, tone: "good" };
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

const planStages: Record<string, Chip> = {
  shaping: { label: "Shaping", tone: "plain" },
  slicing: { label: "Slicing", tone: "plain" },
  filing: { label: "Filing", tone: "plain" },
  implementing: { label: "Implementing", tone: "plain" },
  done: { label: "Done", tone: "good" },
};

function planChip(row: Row): Chip | null {
  if (row.closed_at || row.stage === "closed") return { label: "Closed", tone: "plain" };
  return planStages[row.stage ?? ""] ?? null;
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
  const since = Date.parse(row.opening_since ?? "");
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
  if (pr.ci === "unknown") return ["CI unknown: hopper can't read the checks", "warn"];
  if (pr.ci === "pending" || waits.has("ci")) return ["CI running", "plain"];
  // Past this point CI is passing or there is none; passing is said beside
  // whoever has to act.
  const ci = pr.ci === "passing" ? " · CI passed" : "";
  if (pr.review === "CHANGES_REQUESTED") return ["changes requested" + ci, "bad"];
  if (mergeCard) return ["ready to merge", "good"];
  if (waits.has("reviewers")) return ["waiting on reviewers" + ci, "plain"];
  if (pr.review === "APPROVED") return ["approved" + ci, "good"];
  if (pr.review === "REVIEW_REQUIRED") return ["needs a reviewer" + ci, "warn"];
  if (pr.ci === "passing") return ["CI passed", "plain"];
  return ["open", "plain"];
}

// statusBesideChip is the brief's status without the sentences that only say
// what an open PR's chip says: that the PR is open, at its link, waiting on
// CI or review. A sentence that says anything more is kept whole; nothing
// left hides the status.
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

const waitsOn = "(ci|checks|reviews?|reviewers)(( and |, )(ci|checks|reviews?|reviewers))*";
const restated = [
  new RegExp(`^(the )?pr( #\\d+)?( is)? (open|opened|up)( (and |, )?(waiting (on|for) ${waitsOn}|ci (is )?running))?$`),
  new RegExp(`^(now )?waiting (on|for) ${waitsOn}$`),
  /^ci (is )?running$/,
];

function restatesPR(sentence: string, url: string): boolean {
  const s = sentence
    .split(url)
    .join(" ")
    .toLowerCase()
    .replace(/[^a-z0-9#]+/g, " ")
    .trim();
  return restated.some((re) => re.test(s));
}
