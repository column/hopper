import type { Request, Row, State } from "../../api/client";

function oldest(requests: Request[]): Request[] {
  return [...requests].sort((a, b) => Date.parse(a.created_at) - Date.parse(b.created_at) || a.id.localeCompare(b.id));
}

function firstAsked(row: Row): number {
  return Math.min(...row.requests.map((r) => Date.parse(r.created_at)));
}

export const stateOrder: State[] = ["needs you", "working", "later"];

// queued is the rows the queue shows: those held on something other than Ben
// or an agent are in the Later pane instead.
export function queued(rows: Row[]): Row[] {
  return rows.filter((r) => r.state !== "later");
}

// orderTasks lists each task once, grouped by state in stateOrder: those with
// cards first within needs you, the longest waiting at the top, then the
// rest in the daemon's order.
export function orderTasks(rows: Row[]): Row[] {
  const asking = rows.filter((r) => r.requests.length > 0).sort((a, b) => firstAsked(a) - firstAsked(b));
  const rest = rows.filter((r) => r.requests.length === 0);
  const rank = (r: Row) => stateOrder.indexOf(r.state);
  // A stable sort keeps the tasks with cards ahead within their state.
  return [...asking, ...rest].sort((a, b) => rank(a) - rank(b));
}

// openCards is a task's open requests not already answered, oldest first.
export function openCards(row: Row, sent: ReadonlySet<string>): Request[] {
  return oldest(row.requests).filter((r) => !sent.has(r.id));
}

// nextWaiting is the task to answer after the one at id: the next one below
// it with a card not already answered, else the first such one above it.
export function nextWaiting(tasks: Row[], id: string, sent: ReadonlySet<string>): Row | null {
  const waits = (r: Row) => r.id !== id && openCards(r, sent).length > 0;
  const at = tasks.findIndex((r) => r.id === id);
  return tasks.slice(at + 1).find(waits) ?? tasks.slice(0, Math.max(at, 0)).find(waits) ?? null;
}
