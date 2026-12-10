import { useEffect, useRef } from "react";
import { cn } from "@/lib/utils";
import type { Row, State } from "~/api/client";
import { isDown, isUp, useKeys } from "~/lib/keys";
import { age } from "~/lib/time";
import { openCards, stateOrder } from "./order";

const groupTitles: Record<State, string> = { "needs you": "Needs you", working: "Working", waiting: "Waiting" };

interface Props {
  tasks: Row[];
  selectedId: string | null;
  sent: ReadonlySet<string>;
  now: number;
  onSelect: (id: string) => void;
}

// QueueList is the first column: every task once, under its state.
export function QueueList({ tasks, selectedId, sent, now, onSelect }: Props) {
  const selectedRef = useRef<HTMLLIElement>(null);
  const index = tasks.findIndex((t) => t.id === selectedId);

  useEffect(() => {
    selectedRef.current?.scrollIntoView({ block: "nearest" });
  }, [selectedId]);

  useKeys((e) => {
    if (tasks.length === 0) return false;
    if (isDown(e)) {
      onSelect(tasks[Math.min(index + 1, tasks.length - 1)].id);
      return true;
    }
    if (isUp(e)) {
      onSelect(tasks[Math.max(index - 1, 0)].id);
      return true;
    }
    return false;
  });

  if (tasks.length === 0) return <p className="p-4 text-[13px] text-muted-foreground">No tasks</p>;
  return (
    <div className="no-scrollbar min-h-0 flex-1 overflow-y-auto">
      {stateOrder.map((state) => {
        const group = tasks.filter((t) => t.state === state);
        if (group.length === 0) return null;
        return (
          <section key={state}>
            <h3
              className={cn(
                "sticky top-0 z-10 flex items-baseline gap-2 border-b bg-background px-4 pt-6 pb-2 text-[15px] font-semibold",
                state === "needs you" ? "text-orange-600 dark:text-orange-400" : "text-foreground",
              )}
            >
              {groupTitles[state]}
              <span className="font-normal text-muted-foreground tabular-nums">{group.length}</span>
            </h3>
            <ul>
              {group.map((task) => {
                const card = openCards(task, sent)[0];
                const selected = task.id === selectedId;
                return (
                  <li
                    key={task.id}
                    ref={selected ? selectedRef : undefined}
                    aria-current={selected || undefined}
                    onClick={() => onSelect(task.id)}
                    className={cn(
                      "flex h-10 cursor-pointer items-center gap-3 border-b px-4 text-[14px] hover:bg-gray-50 dark:hover:bg-white/[0.04]",
                      state === "waiting" && "text-muted-foreground",
                      selected && "bg-gray-100 hover:bg-gray-100 dark:bg-white/[0.07] dark:hover:bg-white/[0.07]",
                    )}
                  >
                    <span className="min-w-0 flex-1 truncate">{task.title}</span>
                    <span className="shrink-0 text-[12px] text-muted-foreground tabular-nums">{age(card?.created_at ?? task.since, now)}</span>
                  </li>
                );
              })}
            </ul>
          </section>
        );
      })}
    </div>
  );
}
