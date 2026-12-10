import type { Loop } from "../../api/client";

// loopLine is the agent review in one line, for the task pane.
export function loopLine(l: Loop): string {
  const extra = l.extended > 0 ? `, ${l.extended} past the cap` : "";
  if (l.phase === "ben") {
    return l.waiting_on === "coder" ? "No agent review: the work comes to you when the coder finishes" : `Agent review ended in round ${l.round}${extra}`;
  }
  const move = l.waiting_on === "reviewer" ? "the reviewer's turn" : "the coder is fixing what the reviewer found";
  return `Agent review, round ${l.round}${extra}: ${move}`;
}

// skipLabel says what skipping the agent review does now.
export function skipLabel(l: Loop | undefined): string {
  return l?.phase === "agent" ? "End the agent review now and send the work to you" : "Send the work to you when the coder finishes, with no agent review";
}
