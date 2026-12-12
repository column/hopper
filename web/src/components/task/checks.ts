import type { Check, CheckState } from "../../api/client";

const nsPerMinute = 60_000_000_000;

// atText is when a check runs, as hopper validate add takes it: deploy+0,
// deploy+2h, deploy+7d.
export function atText(offset: number): string {
  const minutes = Math.round(offset / nsPerMinute);
  if (minutes <= 0) return "deploy+0";
  if (minutes % 1440 === 0) return `deploy+${minutes / 1440}d`;
  if (minutes % 60 === 0) return `deploy+${minutes / 60}h`;
  return `deploy+${minutes}m`;
}

const stateText: Record<CheckState, string> = {
  waiting: "Waiting",
  running: "Running",
  failed: "Failed · your call",
  passed: "Passed",
  accepted: "Failed · accepted",
  sent_back: "Failed · sent back",
  cancelled: "Cancelled",
};

// checkLine is the line under a check: its state, then when it is due or
// was decided.
export function checkLine(c: Check, now: number): string {
  const parts = [stateText[c.state] ?? c.state];
  if (c.state === "waiting") {
    parts.push(c.due_at ? `due ${when(c.due_at, now)}` : `${atText(c.offset)}, after the deploy`);
  } else if (c.decided_at) {
    parts.push(when(c.decided_at, now));
  } else if (c.due_at) {
    parts.push(`due ${when(c.due_at, now)}`);
  }
  return parts.join(" · ");
}

// when is a time as the page shows one: the time today, else the date too.
export function when(at: string, now: number): string {
  const d = new Date(at);
  const today = new Date(now);
  const time = d.toLocaleTimeString("en-US", { hour: "numeric", minute: "2-digit" });
  if (d.toDateString() === today.toDateString()) return time;
  const day = d.toLocaleDateString("en-US", { month: "short", day: "numeric", ...(d.getFullYear() !== today.getFullYear() && { year: "numeric" }) });
  return `${day}, ${time}`;
}

// checksSummary is the section's heading: how many there are and how many
// are still to be decided.
export function checksSummary(checks: Check[]): string {
  const open = checks.filter((c) => c.state === "waiting" || c.state === "running" || c.state === "failed").length;
  return open > 0 ? `Checks · ${open} of ${checks.length} open` : "Checks";
}

// dueLine says when a done ticket's later checks come due, from the due
// times of those waiting: "1 check on Dec 19", "2 checks, last on Jan 2", or
// "1 check at 3:00 PM" today. It is "" when none waits with a time.
export function dueLine(due: string[], now: number): string {
  const times = due.map((d) => Date.parse(d)).filter((t) => !Number.isNaN(t));
  if (times.length === 0) return "";
  const last = onDay(Math.max(...times), now);
  return times.length === 1 ? `1 check ${last}` : `${times.length} checks, last ${last}`;
}

// pendingLine is the plan's line for its tickets' later checks: "2 checks
// pending, last on Jan 2", or "" for none.
export function pendingLine(due: string[], now: number): string {
  const times = due.map((d) => Date.parse(d)).filter((t) => !Number.isNaN(t));
  if (times.length === 0) return "";
  const last = onDay(Math.max(...times), now);
  return times.length === 1 ? `1 check pending, ${last}` : `${times.length} checks pending, last ${last}`;
}

// waitingDue are the due times of the checks that wait with one.
export function waitingDue(checks: Check[] | undefined): string[] {
  return (checks ?? []).filter((c) => c.state === "waiting" && c.due_at).map((c) => c.due_at as string);
}

// onDay is "on Dec 19", or "at 3:00 PM" for a time today.
function onDay(at: number, now: number): string {
  const d = new Date(at);
  const today = new Date(now);
  if (d.toDateString() === today.toDateString()) return "at " + d.toLocaleTimeString("en-US", { hour: "numeric", minute: "2-digit" });
  const sameYear = d.getFullYear() === today.getFullYear();
  return "on " + d.toLocaleDateString("en-US", { month: "short", day: "numeric", ...(!sameYear && { year: "numeric" }) });
}

// evidenceLines is a check's evidence as the page shows it folded: its first
// non-empty line, and whether more follows.
export function evidenceLines(evidence: string | undefined): { first: string; more: boolean } {
  const lines = (evidence ?? "").split("\n").filter((l) => l.trim() !== "");
  return { first: lines[0]?.trim() ?? "", more: lines.length > 1 };
}
