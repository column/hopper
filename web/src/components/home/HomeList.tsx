import { useEffect, useRef, useState } from "react";
import { cn } from "@/lib/utils";
import type { PlanSummary, Row, Step } from "~/api/client";
import { openCards } from "~/components/queue/order";
import { StageChip } from "~/components/task/StageChip";
import { isDown, isUp, useKeys } from "~/lib/keys";
import { age } from "~/lib/time";
import { type Home, planLine, planWaiting, planWhere, type RailItem, railItems, stepBar } from "./home";
import { PlanGlyph, TaskGlyph } from "./TaskGlyph";

interface Props {
  home: Home;
  rows: Row[];
  sent: ReadonlySet<string>;
  now: number;
  onOpen: (item: RailItem) => void;
}

// HomeList is the home page: the plans in flight, then the tasks and chats
// under no plan. j/k move the focus, Enter opens; nothing moves by itself.
export function HomeList({ home, rows, sent, now, onOpen }: Props) {
  const items = railItems(home, rows, null);
  const [focus, setFocus] = useState(0);
  const at = Math.min(focus, items.length - 1);
  const listRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    listRef.current?.querySelector<HTMLElement>("[data-focused]")?.scrollIntoView({ block: "nearest" });
  }, [at]);

  useKeys((e) => {
    if (items.length === 0) return false;
    if (isDown(e)) {
      setFocus(Math.min(at + 1, items.length - 1));
      return true;
    }
    if (isUp(e)) {
      setFocus(Math.max(at - 1, 0));
      return true;
    }
    if (e.key === "Enter" && at >= 0) {
      onOpen(items[at]);
      return true;
    }
    return false;
  });

  const plans = items.filter((i) => i.kind === "plan");
  const rest = items.filter((i) => i.kind === "task");
  if (items.length === 0) {
    return (
      <p className="p-6 text-note text-muted-foreground">
        No plans, tasks or chats: m starts a plan, n files a task, c starts a chat.
      </p>
    );
  }
  const focused = (i: RailItem) => items.indexOf(i) === at;
  return (
    <div ref={listRef} className="min-h-0 flex-1 overflow-y-auto">
      <div className="mx-auto grid max-w-4xl gap-8 px-4 py-6 sm:px-6">
        {plans.length > 0 && (
          <section className="grid gap-2.5">
            <h2 className="text-heading font-semibold">Plans in flight</h2>
            {plans.map((i) => (
              <PlanCard key={i.id} plan={i.plan} waiting={planWaiting(i.plan, rows, sent)} now={now} focused={focused(i)} onOpen={() => onOpen(i)} />
            ))}
          </section>
        )}
        {rest.length > 0 && (
          <section className="grid gap-1">
            <h2 className="mb-1.5 text-heading font-semibold">Tasks and chats</h2>
            <ul className="grid gap-0.5">
              {rest.map((i) => i.kind === "task" && <TaskLine key={i.id} row={i.row} sent={sent} now={now} focused={focused(i)} onOpen={() => onOpen(i)} />)}
            </ul>
          </section>
        )}
      </div>
    </div>
  );
}

const focusRing = "ring-2 ring-ring/60";

function PlanCard({ plan, waiting, now, focused, onOpen }: { plan: PlanSummary; waiting: number; now: number; focused: boolean; onOpen: () => void }) {
  const line = planLine(plan, now);
  const where = planWhere(plan);
  return (
    <button
      type="button"
      data-focused={focused || undefined}
      onClick={onOpen}
      className={cn(
        "grid w-full gap-1.5 rounded-lg border bg-card px-4 py-3 text-left shadow-xs transition-colors hover:bg-black/[0.02] dark:hover:bg-white/[0.03]",
        focused && focusRing,
      )}
    >
      <div className="flex min-w-0 items-baseline gap-2.5">
        <PlanGlyph className="self-center" />
        {plan.ticket && <span className="shrink-0 text-meta text-muted-foreground tabular-nums">{plan.ticket}</span>}
        <span className="min-w-0 flex-1 truncate text-body font-medium">{plan.title}</span>
        {waiting > 0 && <NeedsYou count={waiting} />}
      </div>
      {where && <p className="line-clamp-2 text-note text-muted-foreground [overflow-wrap:anywhere]">{where}</p>}
      <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 text-meta text-muted-foreground">
        <StepBar plan={plan} />
        <span className="tabular-nums">{line.counts || stageLabel(plan.stage)}</span>
        {line.extra.length > 0 && <span className="ml-auto">{line.extra.join(" · ")}</span>}
      </div>
    </button>
  );
}

// stageLabel stands in for the counts of a plan with no tickets yet.
function stageLabel(stage: string): string {
  return stage ? `${stage.charAt(0).toUpperCase()}${stage.slice(1)}` : "";
}

export function NeedsYou({ count }: { count: number }) {
  return (
    <span className="inline-flex shrink-0 items-center gap-1 text-meta font-medium text-orange-600 tabular-nums dark:text-orange-400">
      <span aria-hidden className="size-1.5 rounded-full bg-current" />
      {count} need{count === 1 ? "s" : ""} you
    </span>
  );
}

const stepColours: Record<Step, string> = {
  done: "bg-seafoam-500 dark:bg-seafoam-400",
  validating: "bg-seafoam-300 dark:bg-seafoam-600",
  shipping: "bg-gray-500 dark:bg-gray-400",
  coding: "bg-gray-400 dark:bg-gray-500",
  todo: "bg-gray-200 dark:bg-white/[0.12]",
};

function StepBar({ plan }: { plan: PlanSummary }) {
  const bar = stepBar(plan);
  if (bar.length === 0) return null;
  return (
    <span aria-hidden className="flex h-1.5 w-32 shrink-0 gap-px overflow-hidden rounded-full">
      {bar.map((s) => (
        <span key={s.step} className={stepColours[s.step]} style={{ flexGrow: s.share }} />
      ))}
    </span>
  );
}

const stateTone = { "needs you": "text-orange-600 dark:text-orange-400", working: "text-muted-foreground", waiting: "text-muted-foreground" };

function TaskLine({ row, sent, now, focused, onOpen }: { row: Row; sent: ReadonlySet<string>; now: number; focused: boolean; onOpen: () => void }) {
  const card = openCards(row, sent)[0];
  return (
    <li>
      <button
        type="button"
        data-focused={focused || undefined}
        onClick={onOpen}
        className={cn("flex w-full min-w-0 items-center gap-2.5 rounded-md px-2.5 py-1.5 text-left text-body hover:bg-black/[0.035] dark:hover:bg-white/[0.04]", focused && focusRing)}
      >
        <TaskGlyph row={row} now={now} />
        <span className="w-20 shrink-0 truncate text-meta text-muted-foreground tabular-nums">{row.kind === "chat" ? "chat" : row.ticket}</span>
        <span className="min-w-0 flex-1 truncate">{row.title}</span>
        <StageChip row={row} now={now} className="hidden shrink-0 sm:inline-flex" />
        <span className={cn("w-16 shrink-0 text-right text-meta", stateTone[row.state])}>{row.state}</span>
        <span className="w-8 shrink-0 text-right text-meta text-muted-foreground tabular-nums">{age(card?.created_at ?? row.since, now)}</span>
      </button>
    </li>
  );
}
