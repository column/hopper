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

// openCards is a task's open requests not already answered, oldest first.
export function openCards(row: Row, sent: ReadonlySet<string>): Request[] {
  return oldest(row.requests).filter((r) => !sent.has(r.id));
}
