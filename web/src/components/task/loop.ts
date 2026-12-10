import type { Loop } from "../../api/client";

// skipLabel says what skipping the agent review does now.
export function skipLabel(l: Loop | undefined): string {
  return l?.phase === "agent" ? "End the agent review now and send the work to you" : "Send the work to you when the coder finishes, with no agent review";
}
