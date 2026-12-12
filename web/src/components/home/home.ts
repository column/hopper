import type { PlanSummary, Row, Step, View } from "../../api/client";
import { dueLine } from "../task/checks.js";
import { openCards, orderTasks, type Parents } from "../queue/order.js";

// Home is what the home page lists: the plans in flight, those that need
// Ben first, then the tasks under no plan and the chats.
export interface Home {
  plans: PlanSummary[];
  rest: Row[];
}

// homeOf splits the view into home's two lists. A plan's own row and its
// tickets' rows belong to the plan, not to the tasks and chats.
export function homeOf(view: Pick<View, "rows" | "plans"> | undefined, sent: ReadonlySet<string>, parents: Parents = new Map()): Home {
  const plans = view?.plans ?? [];
  const rows = view?.rows ?? [];
  const owned = new Set(plans.flatMap((p) => [p.task_id, ...p.tickets]));
  const rest = orderTasks(
    rows.filter((r) => !owned.has(r.id) && r.kind !== "plan"),
    parents,
  );
  const needs = (p: PlanSummary) => (planWaiting(p, rows, sent) > 0 ? 0 : 1);
  return { plans: [...plans].sort((a, b) => needs(a) - needs(b)), rest };
}

// planWaiting counts the cards on the plan and its open tickets Ben has not
// answered yet.
export function planWaiting(plan: PlanSummary, rows: Row[], sent: ReadonlySet<string>): number {
  const ids = new Set([plan.task_id, ...plan.tickets]);
  return rows.filter((r) => ids.has(r.id)).reduce((n, r) => n + openCards(r, sent).length, 0);
}

// RailItem is a row of the rail, and of home's list: a plan, or a task or
// chat, nested when it is a ticket of the expanded plan.
export type RailItem =
  | { kind: "plan"; id: string; plan: PlanSummary; needsYou: boolean }
  | { kind: "task"; id: string; row: Row; needsYou: boolean; nested: boolean };

// railItems lists home's plans, the expanded one followed by its open
// tickets, then the tasks and chats. A row needs Ben as the daemon says: a
// task by its state, a plan while it or a ticket has a card, so an answer
// sent but not yet closed doesn't move the selection twice.
export function railItems(home: Home, rows: Row[], expanded: string | null): RailItem[] {
  const byId = new Map(rows.map((r) => [r.id, r]));
  const items: RailItem[] = [];
  for (const plan of home.plans) {
    items.push({ kind: "plan", id: plan.task_id, plan, needsYou: plan.waiting > 0 });
    if (plan.task_id !== expanded) continue;
    for (const id of plan.tickets) {
      const row = byId.get(id);
      if (row) items.push({ kind: "task", id, row, needsYou: row.state === "needs you", nested: true });
    }
  }
  for (const row of home.rest) items.push({ kind: "task", id: row.id, row, needsYou: row.state === "needs you", nested: false });
  return items;
}

// planOf is the plan a task belongs to, or the plan itself: by its open
// tickets, or for a closed ticket, by the parent it is filed under.
export function planOf(plans: PlanSummary[], taskId: string | undefined, row?: Pick<Row, "kind" | "parent_id"> | null): PlanSummary | undefined {
  if (!taskId) return undefined;
  return plans.find(
    (p) => p.task_id === taskId || p.tickets.includes(taskId) || (!!p.parent_id && row?.kind !== "plan" && row?.parent_id === p.parent_id),
  );
}

// taskPath is where the page shows a task: a plan on its own route.
export function taskPath(id: string, plan: boolean): string {
  return plan ? `/plans/${id}` : `/tasks/${id}`;
}

// upPath is where `u` goes from taskId: a ticket's plan, else home.
export function upPath(plans: PlanSummary[], taskId: string | undefined, row?: Pick<Row, "kind" | "parent_id"> | null): string {
  const plan = planOf(plans, taskId, row);
  return plan && plan.task_id !== taskId ? taskPath(plan.task_id, true) : "/";
}

// nextNeedsYouItem is the item to move to when the one Ben was on, at
// index, stops needing him: the first below that still needs him, else the
// last above. null when nothing needs him.
export function nextNeedsYouItem(items: RailItem[], index: number): RailItem | null {
  const after = items.slice(Math.max(index, 0)).find((i) => i.needsYou);
  if (after) return after;
  return (
    items
      .slice(0, Math.max(index, 0))
      .reverse()
      .find((i) => i.needsYou) ?? null
  );
}

// itemCards counts the cards on a rail row Ben has not answered: a plan's
// across it and its open tickets.
export function itemCards(item: RailItem, rows: Row[], sent: ReadonlySet<string>): number {
  return item.kind === "plan" ? planWaiting(item.plan, rows, sent) : openCards(item.row, sent).length;
}

// nextToAnswer is where answering a card on the row at id moves: nowhere
// while that row has cards left, else the next row of the rail below it
// with a card, else the first above. null stays put.
export function nextToAnswer(items: RailItem[], rows: Row[], id: string, sent: ReadonlySet<string>): RailItem | null {
  const at = items.findIndex((i) => i.id === id);
  if (at >= 0 && itemCards(items[at], rows, sent) > 0) return null;
  const waits = (i: RailItem) => i.id !== id && itemCards(i, rows, sent) > 0;
  return items.slice(at + 1).find(waits) ?? items.slice(0, Math.max(at, 0)).find(waits) ?? null;
}

// planWhere is the plan's first lines on home: where it stands, or its goal
// while that is empty.
export function planWhere(plan: PlanSummary): string {
  return (plan.where || plan.goal).trim();
}

// planLine is the plan's counts by step, then auto mode and its later
// checks: "6 done · 1 coding · 3 todo", "auto", "1 check on Dec 19". A done
// plan with a reopened ticket says so.
export function planLine(plan: PlanSummary, now: number): { counts: string; extra: string[] } {
  const counts = plan.reopened.length > 0 ? `done · ${plan.reopened.join(", ")} reopened` : stepOrder.flatMap((st) => countOf(plan, st)).join(" · ");
  const extra = [plan.auto ? "auto" : "", dueLine(plan.pending_checks, now)].filter(Boolean);
  return { counts, extra };
}

// stepOrder is home's order of the counts: what is done first, then what is
// moving, then what has not started.
const stepOrder: Step[] = ["done", "validating", "shipping", "coding", "todo"];

function countOf(plan: PlanSummary, step: Step): string[] {
  const n = plan.steps.find((s) => s.step === step)?.count ?? 0;
  return n > 0 ? [`${n} ${step}`] : [];
}

// stepBar is the plan's bar: one segment per step with tickets at it, in
// the counts' order, sized by its share.
export function stepBar(plan: PlanSummary): { step: Step; share: number }[] {
  const total = plan.steps.reduce((n, s) => n + s.count, 0);
  if (total === 0) return [];
  return stepOrder.flatMap((step) => {
    const n = plan.steps.find((s) => s.step === step)?.count ?? 0;
    return n > 0 ? [{ step, share: n / total }] : [];
  });
}
