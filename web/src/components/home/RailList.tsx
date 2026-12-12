import { useEffect, useRef } from "react";
import { cn } from "@/lib/utils";
import type { Row } from "~/api/client";
import { openCards } from "~/components/queue/order";
import { isDown, isUp, useKeys } from "~/lib/keys";
import { age } from "~/lib/time";
import { planWaiting, type RailItem } from "./home";
import { PlanGlyph, TaskGlyph } from "./TaskGlyph";

interface Props {
  items: RailItem[];
  rows: Row[];
  selectedId: string | null;
  sent: ReadonlySet<string>;
  now: number;
  onSelect: (item: RailItem) => void;
}

// RailList is the rail beside a plan or task: the plans, the one Ben is on
// open to its tickets, then the tasks and chats. j/k open the next row, as
// the queue did; each row is a button, so Tab and Enter open one too.
export function RailList({ items, rows, selectedId, sent, now, onSelect }: Props) {
  const listRef = useRef<HTMLDivElement>(null);
  const index = items.findIndex((i) => i.id === selectedId);

  useEffect(() => {
    listRef.current?.querySelector<HTMLElement>("[aria-current]")?.scrollIntoView({ block: "nearest" });
  }, [selectedId]);

  useKeys((e) => {
    if (items.length === 0) return false;
    if (isDown(e)) {
      onSelect(items[Math.min(index + 1, items.length - 1)]);
      return true;
    }
    if (isUp(e)) {
      onSelect(items[Math.max(index - 1, 0)]);
      return true;
    }
    return false;
  });

  const firstTask = items.findIndex((i) => i.kind === "task" && !i.nested);
  return (
    <div ref={listRef} className="no-scrollbar min-h-0 flex-1 overflow-y-auto">
      <ul className="pb-3">
        {items.map((item, n) => (
          <RailRow key={item.id} item={item} rows={rows} sent={sent} now={now} selected={item.id === selectedId} heading={heading(items, n, firstTask)} onSelect={() => onSelect(item)} />
        ))}
      </ul>
    </div>
  );
}

function heading(items: RailItem[], n: number, firstTask: number): string | null {
  if (n === 0 && items[0].kind === "plan") return "Plans";
  if (n === firstTask) return "Tasks and chats";
  return null;
}

function RailRow({ item, rows, sent, now, selected, heading, onSelect }: { item: RailItem; rows: Row[]; sent: ReadonlySet<string>; now: number; selected: boolean; heading: string | null; onSelect: () => void }) {
  const nested = item.kind === "task" && item.nested;
  return (
    <>
      {heading && <li className="px-4 pt-4 pb-1 text-meta font-medium text-muted-foreground">{heading}</li>}
      <li aria-current={selected || undefined} className={cn("px-1.5 text-body", nested && "pl-5")}>
        <button
          type="button"
          onClick={onSelect}
          className={cn(
            "my-px flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-1.5 text-left transition-colors outline-none hover:bg-black/[0.035] focus-visible:ring-2 focus-visible:ring-ring/60 dark:hover:bg-white/[0.04]",
            selected && "bg-background shadow-xs ring-1 ring-black/[0.06] hover:bg-background dark:bg-white/[0.07] dark:shadow-none dark:ring-white/[0.06] dark:hover:bg-white/[0.07]",
          )}
        >
          {item.kind === "plan" ? <PlanRow item={item} rows={rows} sent={sent} /> : <TaskRow row={item.row} sent={sent} now={now} nested={nested} />}
        </button>
      </li>
    </>
  );
}

function PlanRow({ item, rows, sent }: { item: Extract<RailItem, { kind: "plan" }>; rows: Row[]; sent: ReadonlySet<string> }) {
  const waiting = planWaiting(item.plan, rows, sent);
  return (
    <>
      <PlanGlyph />
      <span className="min-w-0 flex-1 truncate font-medium">{item.plan.title}</span>
      {waiting > 0 && <span className="shrink-0 text-meta font-medium text-orange-600 tabular-nums dark:text-orange-400">{waiting}</span>}
    </>
  );
}

function TaskRow({ row, sent, now, nested }: { row: Row; sent: ReadonlySet<string>; now: number; nested: boolean }) {
  const card = openCards(row, sent)[0];
  const needs = row.state === "needs you";
  return (
    <>
      <TaskGlyph row={row} now={now} />
      <span className="min-w-0 flex-1 truncate">
        {nested && row.ticket && <span className="mr-1.5 text-meta text-muted-foreground tabular-nums">{row.ticket}</span>}
        {row.title}
      </span>
      <span className={cn("shrink-0 text-meta tabular-nums", needs ? "text-orange-600 dark:text-orange-400" : "text-muted-foreground")}>{age(card?.created_at ?? row.since, now)}</span>
    </>
  );
}
