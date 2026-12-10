import type { Said } from "../api/client";

// waitingOnAgent is whether a message Ben sent has yet to reach the agent.
export function waitingOnAgent(said: readonly Said[]): boolean {
  return said.some((s) => s.by === "ben" && s.queued);
}

// shownThread is the thread to show: the daemon's, oldest first, with what Ben
// just sent and the daemon has yet to list.
export function shownThread(said: readonly Said[], sending: string | null): Said[] {
  const thread = [...said];
  if (sending && !thread.some((s) => s.by === "ben" && s.body === sending)) {
    thread.push({ id: "sending", by: "ben", body: sending, at: "", queued: true });
  }
  return thread;
}
