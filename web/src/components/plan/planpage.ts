import type { CheckState, Decision, PlanTicket, PlanView, Question, Request, Review, ReviewersCard, Row, Step } from "../../api/client";
import { openCards } from "../queue/order.js";

// planTaskIds are the tasks whose cards wait on Ben on the plan's page: the
// plan's own and every ticket's, from the plan detail, so a done plan still
// finds a reopened ticket. A sub-plan's cards wait on its own page.
export function planTaskIds(taskId: string, plan: Pick<PlanView, "tickets"> | undefined): Set<string> {
  const ids = new Set([taskId]);
  for (const t of plan?.tickets ?? []) if (t.task_id && !t.plan) ids.add(t.task_id);
  return ids;
}

// CardGroup is what Ben does with a card.
export type CardGroup = "decide" | "approve" | "failed" | "stuck";

export const groupOrder: CardGroup[] = ["decide", "approve", "failed", "stuck"];

export const groupNames: Record<CardGroup, string> = {
  decide: "Decide",
  approve: "Approve",
  failed: "Failed checks",
  stuck: "Stuck",
};

// stuckActions are the questions hopper raises when work stopped on its own:
// an agent that would not start, or a review loop that cannot go on.
const stuckActions = new Set(["start_failed", "loop_cap", "reviewer_silent"]);

// cardGroup puts a card where Ben batches it: runs and grants to approve, a
// failed check, work that is stuck, and everything else to decide.
export function cardGroup(r: Pick<Request, "type" | "payload">): CardGroup {
  switch (r.type) {
    case "run":
    case "run_grant":
      return "approve";
    case "error":
    case "problem":
      return "stuck";
    case "reviewers":
      return (r.payload as Partial<ReviewersCard> | null)?.why === "reviewbot_stuck" ? "stuck" : "decide";
    case "question": {
      const action = (r.payload as Question | null)?.action ?? "";
      if (action === "check_failed") return "failed";
      if (stuckActions.has(action)) return "stuck";
      return "decide";
    }
    default:
      return "decide";
  }
}

// Waiting is one open card on the plan's page, with the task it is on.
export interface Waiting {
  request: Request;
  row: Row;
  group: CardGroup;
}

// waitingOn is every open card for Ben on the plan and its tickets, in its
// group's order, then the plan's own before its tickets', then oldest first.
export function waitingOn(rows: Row[], ids: Set<string>, planId: string, sent: ReadonlySet<string>): Waiting[] {
  const cards = rows.filter((r) => ids.has(r.id) && (r.id === planId || r.kind !== "plan")).flatMap((row) => openCards(row, sent).map((request) => ({ request, row, group: cardGroup(request) })));
  const rank = (w: Waiting) => groupOrder.indexOf(w.group) * 2 + (w.row.id === planId ? 0 : 1);
  return cards.sort((a, b) => rank(a) - rank(b) || Date.parse(a.request.created_at) - Date.parse(b.request.created_at));
}

// grouped splits the cards by group, leaving empty groups out.
export function grouped(cards: Waiting[]): { group: CardGroup; cards: Waiting[] }[] {
  return groupOrder.flatMap((group) => {
    const in_ = cards.filter((c) => c.group === group);
    return in_.length > 0 ? [{ group, cards: in_ }] : [];
  });
}

// cardText is the text Ben reads on a card, where an agent cites a decision.
export function cardText(r: Pick<Request, "title" | "payload">): string {
  const p = (r.payload ?? {}) as Partial<Question & Review & { summary: string; context: string }>;
  return [r.title, p.text, p.context, p.summary, p.next].filter(Boolean).join("\n");
}

// citedDecisions are the plan's decisions a card cites by id (D-3), in the
// plan brief's order. A card that cites none has none beside it.
export function citedDecisions(r: Pick<Request, "title" | "payload">, decisions: Decision[]): Decision[] {
  const cited = new Set(Array.from(cardText(r).matchAll(/\bD-(\d+)\b/g), (m) => `D-${m[1]}`));
  return decisions.filter((d) => cited.has(d.id));
}

export const steps: Step[] = ["todo", "coding", "shipping", "validating", "done"];

// Lane is one swimlane of the board: a repo's tickets by step, in the plan's
// order. repo is "" when the plan is in one repo and the lane is unlabelled.
export interface Lane {
  repo: string;
  columns: Record<Step, PlanTicket[]>;
}

// stepOf is the board's column for a ticket: its step, or todo while it
// has none yet.
function stepOf(t: Pick<PlanTicket, "step">): Step {
  return t.step && steps.includes(t.step) ? t.step : "todo";
}

// subPlans are the plans filed under the plan's ticket. They have no step:
// the board shows each as one row that opens its own page.
export function subPlans(tickets: PlanTicket[]): PlanTicket[] {
  return tickets.filter((t) => t.plan);
}

// boardLanes lays the tickets out by step, with a lane per repo only when
// the plan spans more than one. A ticket with no step yet is todo; a
// sub-plan is not in a column.
export function boardLanes(all: PlanTicket[]): Lane[] {
  const tickets = all.filter((t) => !t.plan);
  const repos = Array.from(new Set(tickets.map((t) => t.repo ?? "")));
  const multi = repos.filter(Boolean).length > 1;
  const lanes = multi ? repos : [""];
  return lanes.map((repo) => {
    const columns = Object.fromEntries(steps.map((s) => [s, [] as PlanTicket[]])) as Record<Step, PlanTicket[]>;
    for (const t of tickets) {
      if (multi && (t.repo ?? "") !== repo) continue;
      columns[stepOf(t)].push(t);
    }
    return { repo, columns };
  });
}

// stepTotals counts the tickets at each step, for the board's column heads
// and the header, leaving out sub-plans as home does.
export function stepTotals(tickets: PlanTicket[]): Record<Step, number> {
  const totals = Object.fromEntries(steps.map((s) => [s, 0])) as Record<Step, number>;
  for (const t of tickets) if (!t.plan) totals[stepOf(t)]++;
  return totals;
}

// checkCount is a ticket's checks in a few words, from their states: "2
// checks, 1 failed", "1 check passed", or "" for none.
export function checkCount(states: CheckState[] | undefined): string {
  const all = (states ?? []).filter((s) => s !== "cancelled");
  if (all.length === 0) return "";
  const noun = all.length === 1 ? "1 check" : `${all.length} checks`;
  // An accepted check failed: Ben let the failure stand.
  const failed = all.filter((s) => s === "failed" || s === "sent_back" || s === "accepted").length;
  if (failed > 0) return `${noun}, ${failed} failed`;
  if (all.every((s) => s === "passed")) return `${noun} passed`;
  const open = all.filter((s) => s === "waiting" || s === "running").length;
  return open === all.length ? noun : `${noun}, ${open} open`;
}

// shipLine is a shipping ticket's PR or landed commit.
export function shipLine(t: Pick<PlanTicket, "pr_number" | "landed_sha">): string {
  if (t.landed_sha) return t.landed_sha.slice(0, 7);
  return t.pr_number ? `PR #${t.pr_number}` : "";
}

export type TicketsView = "board" | "list";

export const ticketsViewKey = "hopper-plan-tickets";

// readTicketsView is Ben's last choice of board or list, board by default
// and when the browser keeps nothing.
export function readTicketsView(storage: Pick<Storage, "getItem"> | undefined): TicketsView {
  try {
    return storage?.getItem(ticketsViewKey) === "list" ? "list" : "board";
  } catch {
    return "board";
  }
}

export function writeTicketsView(storage: Pick<Storage, "setItem"> | undefined, v: TicketsView): void {
  try {
    storage?.setItem(ticketsViewKey, v);
  } catch {
    // A browser that keeps nothing forgets the choice.
  }
}
