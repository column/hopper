import type { PlanTicket } from "../../api/client";
import type { ChipTone } from "./stage";

// ticketStatus is where a plan's ticket is: its task's stage, its PR, its
// state in Linear once finished there, or why it has no task yet.
export function ticketStatus(t: PlanTicket): { label: string; tone: ChipTone } {
  if (t.landed_sha) return { label: "Landed", tone: "good" };
  if (t.pr_state === "merged") return { label: `Merged #${t.pr_number}`, tone: "good" };
  if (t.closed || t.stage === "closed" || t.finished === "canceled") return { label: "Dropped", tone: "plain" };
  if (t.finished === "completed") return { label: "Done in Linear", tone: "good" };
  if (!t.task_id) return { label: t.hold ? "Held in Backlog" : "No task yet", tone: "plain" };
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

// ticketCounts says how far the plan's tickets are: how many landed or were
// dropped, of all of them.
export function ticketCounts(tickets: PlanTicket[]): string {
  if (tickets.length === 0) return "";
  const settled = tickets.filter((t) => ticketStatus(t).tone === "good" || ticketStatus(t).label === "Dropped").length;
  return `${settled} of ${tickets.length} landed or dropped`;
}
