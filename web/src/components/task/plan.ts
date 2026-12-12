import type { Decided, PlanSuggestion, PlanTicket, Step } from "../../api/client";
import { checkCount } from "../plan/planpage.js";
import { dueLine, pendingLine } from "./checks.js";
import type { ChipTone } from "./stage";

// ticketStatus is where a plan's ticket is: its task's stage, its PR, its
// state in Linear once finished there, or why it has no task yet.
export function ticketStatus(t: PlanTicket): { label: string; tone: ChipTone } {
  if (t.landed_sha) return { label: "Landed", tone: "good" };
  if (t.stage === "rollout" && !t.closed) return { label: `Rolling out #${t.pr_number}`, tone: "plain" };
  if (t.pr_state === "merged") return { label: `Merged #${t.pr_number}`, tone: "good" };
  if (t.closed || t.stage === "closed" || t.finished === "canceled") return { label: "Dropped", tone: "plain" };
  if (t.finished === "completed") return { label: "Done in Linear", tone: "good" };
  if (!t.task_id) return { label: t.hold ? "Held in Backlog" : "No task yet", tone: "plain" };
  if (t.pause_reason) return { label: "Paused", tone: "warn" };
  switch (t.stage) {
    case "queued":
      return { label: t.blocked_by.length > 0 ? "Waiting on blockers" : "Queued", tone: "plain" };
    case "coding":
      return { label: "Coding", tone: "plain" };
    case "review":
      return { label: "In review", tone: "plain" };
    case "pr":
      return { label: t.pr_number ? `PR #${t.pr_number}` : "Opening the PR", tone: "plain" };
    case "landing":
      return { label: "Landing", tone: "plain" };
    case "landed":
      return { label: "Landed", tone: "good" };
  }
  const stage = t.stage ?? "";
  return { label: stage.charAt(0).toUpperCase() + stage.slice(1), tone: "plain" };
}

// stepCounts says how far the plan's tickets are: how many are at each
// step, in step order.
export function stepCounts(steps: { step: Step; count: number }[] | undefined): string {
  return (steps ?? []).map((s) => `${s.count} ${s.step}`).join(" · ");
}

// ticketLine is a ticket's step and where its work is, the step left out
// when the status says the same, then its checks and when later ones are
// due.
export function ticketLine(t: PlanTicket, now: number): string {
  const status = ticketStatus(t).label;
  const due = t.step === "done" ? dueLine(t.pending_checks ?? [], now) : "";
  const line = !t.step || t.step === status.toLowerCase() ? status : `${t.step.charAt(0).toUpperCase()}${t.step.slice(1)} · ${status}`;
  return [line, checkCount(t.check_states), due].filter(Boolean).join(" · ");
}

// planPending is the plan's line for its tickets' later checks, which it
// does not wait for: "2 checks pending, last on Jan 2", or "".
export function planPending(tickets: PlanTicket[], now: number): string {
  return pendingLine(
    tickets.flatMap((t) => t.pending_checks ?? []),
    now,
  );
}

// plannable says whether a task can be made a plan: a queued or coding task
// with a ticket, which becomes the plan's own.
export function plannable(row: { kind: string; stage?: string; ticket?: string; closed_at?: string }): boolean {
  return row.kind === "task" && !row.closed_at && !!row.ticket && (row.stage === "queued" || row.stage === "coding");
}

// suggestionState is where a suggestion stands: who decided it and how, or
// whether it waits on a card.
export function suggestionState(s: PlanSuggestion): string {
  if (s.decided) {
    const who = s.decided_by === "planner" ? "Planner" : "Ben";
    if (s.verdict === "accepted") return `${who} accepted`;
    if (s.verdict === "rejected") return `${who} rejected`;
    return "Decided";
  }
  if (s.request_id) return "On a card";
  return "Waiting";
}

// suggestionHeading names a suggestion's kind and who made it.
export function suggestionHeading(s: PlanSuggestion): string {
  const what = s.kind === "change" ? `Change to ${s.ticket}` : s.kind === "design" ? "Design" : "New ticket";
  return `${what} · from ${s.from_ticket || s.from_task}`;
}

// verdictLabel heads a suggestion's reason: the verdict once decided, or the
// one the revision on Ben's card proposes.
export function verdictLabel(s: PlanSuggestion): string {
  const accept = s.verdict !== "rejected";
  if (s.decided) return accept ? "Accepted" : "Rejected";
  return accept ? "Proposes to accept" : "Proposes to reject";
}

const cardNames: Record<string, string> = {
  question: "Question",
  review: "Review",
  run: "Run",
  run_grant: "Grant",
  reviewers: "Reviewers",
  merge: "Merge",
  close: "Close",
  done: "Done",
  suggestion: "Suggestion",
};

// decidedCard names the kind of thing hopper decided: the card's type, or a
// suggestion the planner decided.
export function decidedCard(d: Decided): string {
  return cardNames[d.card] ?? d.card.charAt(0).toUpperCase() + d.card.slice(1);
}

// decidedWhere is the ticket a decision was on, or its task when it has none.
export function decidedWhere(d: Decided): string {
  return d.ticket || d.task_id;
}
