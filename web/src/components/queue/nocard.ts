import type { Row } from "../../api/client";

export interface PageNote {
  note: string;
  task_id: string;
  fields: Record<string, string>;
}

// noCardNote is what the page tells the daemon when a task shows Needs you
// with no card to answer: whether the view held cards the page took as
// answered, or held none, and how old that view was. Nothing else records
// which, so a card that went missing can be told apart from a task with
// nothing to answer.
export function noCardNote(row: Row, sent: ReadonlySet<string>, seq: number, viewAgeMs: number): PageNote | null {
  if (row.state !== "needs you" || row.requests.some((r) => !sent.has(r.id))) return null;
  return {
    note: "needs you with no card",
    task_id: row.id,
    fields: {
      kind: row.kind,
      reason: row.reason.slice(0, 200),
      requests: row.requests.map((r) => r.id).join(" "),
      taken_as_answered: row.requests.filter((r) => sent.has(r.id)).map((r) => r.id).join(" "),
      view_seq: String(seq),
      view_age_ms: String(Math.round(viewAgeMs)),
    },
  };
}

// noteKey is one report per task and reason for as long as the page is open.
export function noteKey(n: PageNote): string {
  return `${n.task_id}\n${n.fields.reason}\n${n.fields.requests}`;
}
