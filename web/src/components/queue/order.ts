import type { Parent, Request, Row, State, View } from "../../api/client";

function oldest(requests: Request[]): Request[] {
  return [...requests].sort((a, b) => Date.parse(a.created_at) - Date.parse(b.created_at) || a.id.localeCompare(b.id));
}

function firstAsked(row: Row): number {
  return Math.min(...row.requests.map((r) => Date.parse(r.created_at)));
}

// stateOrder is the queue's groups, top to bottom: waiting is the tasks held
// on something other than Ben or an agent, below the ones being worked.
export const stateOrder: State[] = ["needs you", "working", "waiting"];

// orderTasks lists each task once, grouped by state in stateOrder: those with
// cards first within needs you, the longest waiting at the top, then the
// rest in the daemon's order. Within a state, the tasks under one parent move
// up to sit together where the first of them is, a plan ahead of its tickets.
export function orderTasks(rows: Row[], parents: Parents = new Map()): Row[] {
  const asking = rows.filter((r) => r.requests.length > 0).sort((a, b) => firstAsked(a) - firstAsked(b));
  const rest = rows.filter((r) => r.requests.length === 0);
  const rank = (r: Row) => stateOrder.indexOf(r.state);
  // A stable sort keeps the tasks with cards ahead within their state.
  const ordered = [...asking, ...rest].sort((a, b) => rank(a) - rank(b));
  return stateOrder.flatMap((state) => cluster(ordered.filter((r) => r.state === state), parents));
}

// Parents is each task's place under a parent: the parent it is filed
// under, or for a plan, the parent issue its tickets are filed under.
export type Parents = Map<string, Parent>;

// parentsOf reads the view's groups: a task row's parent, and a plan's own
// parent issue, the one whose ticket is the plan's.
export function parentsOf(view: Pick<View, "rows" | "groups"> | undefined): Parents {
  const out: Parents = new Map();
  const byTicket = new Map<string, Parent>();
  for (const g of view?.groups ?? []) {
    if (!g.parent) continue;
    if (g.parent.ticket) byTicket.set(g.parent.ticket, g.parent);
    for (const id of g.tasks) out.set(id, g.parent);
  }
  for (const r of view?.rows ?? []) {
    const own = r.kind === "plan" && r.ticket ? byTicket.get(r.ticket) : undefined;
    if (own) out.set(r.id, own);
  }
  return out;
}

function cluster(rows: Row[], parents: Parents): Row[] {
  const groups = new Map<string, Row[]>();
  const order: Row[][] = [];
  for (const r of rows) {
    const key = parents.get(r.id)?.id;
    const group = key ? groups.get(key) : undefined;
    if (group) {
      if (r.kind === "plan") group.unshift(r);
      else group.push(r);
      continue;
    }
    const fresh = [r];
    if (key) groups.set(key, fresh);
    order.push(fresh);
  }
  return order.flat();
}

// QueueLine is a line of the queue within a state: a task, nested when it
// sits under its plan or its parent's label, or the label of a parent with
// more than one task there and no plan heading them.
export type QueueLine = { kind: "task"; row: Row; nested: boolean } | { kind: "parent"; parent: Parent };

// queueLines lays out one state's tasks, already in orderTasks' order.
export function queueLines(rows: Row[], parents: Parents): QueueLine[] {
  const lines: QueueLine[] = [];
  for (let i = 0; i < rows.length; ) {
    const parent = parents.get(rows[i].id);
    let end = i + 1;
    while (parent && end < rows.length && parents.get(rows[end].id)?.id === parent.id) end++;
    const run = rows.slice(i, end);
    const headed = run[0].kind === "plan";
    if (parent && run.length > 1 && !headed) lines.push({ kind: "parent", parent });
    run.forEach((row, j) => lines.push({ kind: "task", row, nested: run.length > 1 && !(headed && j === 0) }));
    i = end;
  }
  return lines;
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

interface Span {
  top: number;
  bottom: number;
}

// scrollToShow is how far to scroll a list box so row is in view, with a
// little room around it, below a sticky title of height title at the box's
// top: 0 when it is already.
export function scrollToShow(row: Span, box: Span, title: number): number {
  const room = 8;
  if (row.top < box.top + title) return row.top - box.top - title - room;
  if (row.bottom > box.bottom) return row.bottom - box.bottom + room;
  return 0;
}

// nextNeedsYou is the task to move to when the one Ben had selected, at index
// in the list, leaves needs you: the task now in its place in that group, or
// the group's last when it was at the end. null when nothing needs Ben.
export function nextNeedsYou(tasks: Row[], index: number): Row | null {
  const needs = tasks.filter((t) => t.state === "needs you");
  return needs[Math.min(index, needs.length - 1)] ?? null;
}
