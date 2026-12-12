import type { Deploy, Row } from "../../api/client";
import { when } from "./checks.js";

// nextBy is who has the brief's Next, from the task's state: Ben when it
// needs him, its agent while it works, and hopper, with what it waits on,
// while it waits.
export function nextBy(row: Pick<Row, "kind" | "state" | "reason">): string {
  switch (row.state) {
    case "needs you":
      return "You";
    case "working":
      return row.kind === "plan" ? "Plan agent" : "Code agent";
    default:
      return row.reason ? `hopper · ${row.reason}` : "hopper";
  }
}

// DeployRecord is the record beside Live: the last deploy's kind, short
// commit, the link to its ref when it has a web one, and when it went out.
export interface DeployRecord {
  kind: string;
  sha: string;
  href: string;
  when: string;
}

// deployRecord is the proof of what Live says: the task's last deploy.
export function deployRecord(deploys: Deploy[] | undefined, now: number): DeployRecord | null {
  const d = deploys?.at(-1);
  if (!d) return null;
  const href = d.ref && /^https?:\/\//.test(d.ref) ? d.ref : "";
  return { kind: d.kind, sha: d.sha?.slice(0, 7) ?? "", href, when: when(d.at, now) };
}

// liveText is what Live reads: the coder's words, else "Not live yet"
// before any deploy.
export function liveText(live: string | undefined, deploys: Deploy[] | undefined): string {
  if (live) return live;
  return deploys?.length ? "" : "Not live yet";
}

// stepsLine is the todos folded to a line: "3 of 5 done", leaving dropped
// ones out. It is "" when there are none.
export function stepsLine(todos: { state: string }[]): string {
  const kept = todos.filter((t) => t.state !== "dropped");
  if (kept.length === 0) return "";
  return `${kept.filter((t) => t.state === "done").length} of ${kept.length} done`;
}
