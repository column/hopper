import type { TaskQuestion } from "../../api/client";

// questionLimit is the daemon's limit on a question.
export const questionLimit = 4000;

// waitingText is what a question without an answer says: whether it waits
// for the coder's turn to end or for the coder to answer.
export function waitingText(q: TaskQuestion): string {
  switch (q.state) {
    case "queued":
      return "Waiting for the agent; it reads the question when its turn ends";
    case "asked":
      return "Waiting for the agent";
    case "answered":
      return "";
  }
}

// askKey is what a key in the question box does: Enter sends, Shift+Enter is
// a new line, Escape leaves the box. Keys typed while composing are the
// input method's.
export function askKey(e: { key: string; shiftKey: boolean; isComposing: boolean }): "send" | "leave" | null {
  if (e.isComposing) return null;
  if (e.key === "Escape") return "leave";
  if (e.key === "Enter" && !e.shiftKey) return "send";
  return null;
}

// questionToSend is the box's text as a question, or null when there is
// nothing to send.
export function questionToSend(text: string): string | null {
  const q = text.trim();
  return q ? q : null;
}

// waitingCount is how many questions the agent has not answered yet.
export function waitingCount(questions: TaskQuestion[]): number {
  return questions.filter((q) => q.state !== "answered").length;
}
