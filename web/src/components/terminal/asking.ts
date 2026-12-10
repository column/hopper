import type { TaskQuestion } from "../../api/client";

// questionLimit is the daemon's limit on a question.
export const questionLimit = 4000;

export type RowState = "waiting" | "reminded" | "answered";

// rowState is what a question's row says: answered, reminded once the coder
// ended a turn without answering, or waiting.
export function rowState(q: TaskQuestion): RowState {
  if (q.state === "answered") return "answered";
  return q.reminded ? "reminded" : "waiting";
}

// waitingText is what a question without an answer says: whether it waits
// for the coder's turn to end or for the coder to answer.
export function waitingText(q: TaskQuestion): string {
  switch (q.state) {
    case "queued":
      return "Waiting for the agent; it reads the question when its turn ends";
    case "asked":
      return q.reminded ? "Waiting for the agent; hopper reminded it once" : "Waiting for the agent";
    case "answered":
      return "";
  }
}

// firstLine is a question's first non-empty line, cut to limit characters.
export function firstLine(text: string, limit = 90): string {
  const line = text.split("\n").find((l) => l.trim() !== "")?.trim() ?? "";
  return line.length > limit ? line.slice(0, limit - 1) + "…" : line;
}

// newestFirst orders the questions for the list. The daemon sends them in
// the order Ben asked them.
export function newestFirst(questions: TaskQuestion[]): TaskQuestion[] {
  return [...questions].reverse();
}

// selected is the question shown on the right: the one Ben picked while it
// still exists, else the newest.
export function selected(list: TaskQuestion[], id: string | null): TaskQuestion | undefined {
  return list.find((q) => q.id === id) ?? list[0];
}

// moveKey is how a key in the question list moves the selection: j or down
// to the next (older) question, k or up to the previous one.
export function moveKey(key: string): 1 | -1 | 0 {
  if (key === "j" || key === "ArrowDown") return 1;
  if (key === "k" || key === "ArrowUp") return -1;
  return 0;
}

// move is the question delta rows from id in list, kept within it.
export function move(list: TaskQuestion[], id: string | undefined, delta: number): string | undefined {
  if (list.length === 0) return undefined;
  const at = Math.max(0, list.findIndex((q) => q.id === id));
  return list[Math.min(list.length - 1, Math.max(0, at + delta))].id;
}

// unread reports whether the question has an answer Ben has not opened.
export function unread(q: TaskQuestion, seen: ReadonlySet<string>): boolean {
  return q.state === "answered" && !seen.has(q.id);
}

// sentQuestion finds the question Ben just sent: new since before, with the
// text he sent.
export function sentQuestion(list: TaskQuestion[], before: ReadonlySet<string>, text: string): TaskQuestion | undefined {
  return list.find((q) => !before.has(q.id) && q.text === text);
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
