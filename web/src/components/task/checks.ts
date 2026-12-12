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
  } else if (c.state === "running" && c.due_at) {
    parts.push(`due ${when(c.due_at, now)}`);
  } else if (c.decided_at) {
    parts.push(when(c.decided_at, now));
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
