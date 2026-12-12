import type { PRView, Row } from "../../api/client";
import { dueLine, waitingDue } from "./checks.js";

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
// the stored PR and the PR waits. A chat has none; a plan's is its stage. A
// done ticket with later checks says when they come due.
export function stageChip(row: Row, now: number): Chip | null {
  const chip = baseChip(row, now);
  if (!chip || row.step !== "done") return chip;
  const due = dueLine(waitingDue(row.checks), now);
  return due ? { ...chip, label: `${chip.label} · ${due}` } : chip;
}

function baseChip(row: Row, now: number): Chip | null {
  if (row.kind === "chat") return null;
  if (row.kind === "plan") return planChip(row);
  const pr = row.pr;
  if (row.step === "validating") {
    if (row.checks?.some((c) => c.state === "failed")) return { label: "Check failed", tone: "bad" };
    return { label: "Validating", tone: "plain" };
  }
  if (row.stage === "rollout" && !row.closed_at) return { label: `Merged #${pr?.number ?? ""} · rolling out`, tone: "plain", href: pr?.url };
  if (pr?.state === "merged" && pr.prod_live && row.step === "shipping")
    return { label: `Merged #${pr.number} · ${pr.prod_live}`, tone: "plain", href: pr.url };
  if (pr?.state === "merged") return { label: `Merged #${pr.number}`, tone: "good", href: pr.url };
  if (row.landed_sha) return { label: deployed(row) ? "Deployed" : `Landed ${row.landed_sha.slice(0, 7)}`, tone: "good" };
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

// deployed says whether the task's current ship attempt was deployed with its
// repo's deploy command.
function deployed(row: Row): boolean {
  return (row.deploys ?? []).some((d) => d.attempt === row.ship_attempt && d.kind === "deploy");
}

// StatusIcon is the queue's one-glyph stand-in for the chip: what the task
// is doing, in the chip's tone, with the chip's words for a tooltip.
export type StatusGlyph = "chat" | "plan" | "queued" | "coding" | "review" | "pr" | "merged" | "landed" | "closed";

export interface StatusIcon {
  glyph: StatusGlyph;
  tone: ChipTone;
  label: string;
}

export function statusIcon(row: Row, now: number): StatusIcon {
  const chip = stageChip(row, now);
  const tone = chip?.tone ?? "plain";
  const label = chip?.label ?? (row.kind === "chat" ? "Chat" : "");
  const glyph = (g: StatusGlyph): StatusIcon => ({ glyph: g, tone, label });
  if (row.kind === "chat") return glyph("chat");
  if (row.kind === "plan") return glyph("plan");
  if (row.stage === "rollout" && !row.closed_at) return glyph("pr");
  if (row.pr?.state === "merged") return glyph("merged");
  if (row.landed_sha) return glyph("landed");
  if (row.closed_at || row.stage === "closed") return glyph("closed");
  switch (row.stage) {
    case "queued":
      return glyph("queued");
    case "review":
      return glyph("review");
    case "pr":
    case "landing":
      return glyph("pr");
  }
  return glyph("coding");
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
  if (row.waits?.includes("dev-server")) return "waiting on a dev server";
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
  const approvers = reviewedBy(pr, "APPROVED");
  if (pr.review === "CHANGES_REQUESTED") return ["changes requested" + byWhom(reviewedBy(pr, "CHANGES_REQUESTED")) + ci, "bad"];
  if (mergeCard) return ["ready to merge" + (approvers.length ? " · approved" + byWhom(approvers) : ""), "good"];
  if (waits.has("reviewers")) return ["waiting on reviewers" + ci, "plain"];
  if (pr.review === "APPROVED" || (approvers.length && !pr.review)) return ["approved" + byWhom(approvers) + ci, "good"];
  if (pr.review === "REVIEW_REQUIRED") return ["needs a reviewer" + ci, "warn"];
  if (pr.ci === "passing") return ["CI passed", "plain"];
  return ["open", "plain"];
}

// reviewedBy is who stands on the PR with that verdict, by login.
export function reviewedBy(pr: PRView, state: "APPROVED" | "CHANGES_REQUESTED"): string[] {
  return (pr.reviews ?? []).filter((r) => r.state === state).map((r) => r.login);
}

// byWhom names up to two people for a chip, and counts the rest.
function byWhom(logins: string[]): string {
  if (logins.length === 0) return "";
  if (logins.length <= 2) return " by " + logins.join(" and ");
  return ` by ${logins[0]} +${logins.length - 1}`;
}

// reviewsText is who reviewed the PR, for the task's PR section: who
// approved, who asked for changes, or that nobody has approved yet.
export function reviewsText(pr: PRView): string[] {
  const lines: string[] = [];
  const approved = reviewedBy(pr, "APPROVED");
  const changes = reviewedBy(pr, "CHANGES_REQUESTED");
  if (approved.length) lines.push("Approved by " + approved.join(", "));
  if (changes.length) lines.push("Changes requested by " + changes.join(", "));
  if (lines.length === 0 && pr.state === "open") lines.push("Not approved yet");
  return lines;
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
