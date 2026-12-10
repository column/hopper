import { useEffect, useRef } from "react";
import { cn } from "@/lib/utils";
import type { Row, State } from "~/api/client";
import { isDown, isUp, useKeys } from "~/lib/keys";
import { StageChip } from "~/components/task/StageChip";
import { age } from "~/lib/time";
import { openCards, stateOrder } from "./order";

const groupTitles: Record<State, string> = { "needs you": "Needs you", working: "Working", waiting: "Waiting" };

interface Props {
  tasks: Row[];
  chats: Row[];
  selectedId: string | null;
  sent: ReadonlySet<string>;
  now: number;
  onSelect: (id: string) => void;
}

// QueueList is the first column: every task once, under its state, then the
// chats.
export function QueueList({ tasks, chats, selectedId, sent, now, onSelect }: Props) {
  const selectedRef = useRef<HTMLLIElement>(null);
  const all = [...tasks, ...chats];
  const index = all.findIndex((t) => t.id === selectedId);

  useEffect(() => {
    selectedRef.current?.scrollIntoView({ block: "nearest" });
  }, [selectedId]);

  useKeys((e) => {
    if (all.length === 0) return false;
    if (isDown(e)) {
      onSelect(all[Math.min(index + 1, all.length - 1)].id);
      return true;
    }
    if (isUp(e)) {
      onSelect(all[Math.max(index - 1, 0)].id);
      return true;
    }
    return false;
  });

  if (all.length === 0) return <p className="p-4 text-[13px] text-muted-foreground">No tasks</p>;
  const item = (task: Row) => {
    const muted = task.state === "waiting";
    const card = openCards(task, sent)[0];
    const selected = task.id === selectedId;
    return (
      <li
        key={task.id}
        ref={selected ? selectedRef : undefined}
        aria-current={selected || undefined}
        onClick={() => onSelect(task.id)}
        className={cn(
          "grid cursor-pointer gap-1 border-b px-4 py-2.5 text-[14px] hover:bg-gray-50 dark:hover:bg-white/[0.04]",
          muted && "text-muted-foreground",
          selected && "bg-gray-100 hover:bg-gray-100 dark:bg-white/[0.07] dark:hover:bg-white/[0.07]",
        )}
      >
        <div className="flex items-center gap-3">
          <span className="min-w-0 flex-1 truncate">{task.title}</span>
          <span
            className={cn(
              "shrink-0 text-[12px] text-muted-foreground tabular-nums",
              task.kind === "chat" && task.state === "needs you" && "text-orange-600 dark:text-orange-400",
            )}
          >
            {age(card?.created_at ?? task.since, now)}
          </span>
        </div>
        <StageChip row={task} now={now} className="justify-self-start" />
      </li>
    );
  };
  return (
    <div className="no-scrollbar min-h-0 flex-1 overflow-y-auto">
      {stateOrder.map((state) => {
        const group = tasks.filter((t) => t.state === state);
        if (group.length === 0) return null;
        return (
          <section key={state}>
            <GroupTitle tone={state === "needs you" ? "urgent" : "plain"} title={groupTitles[state]} count={group.length} />
            <ul>{group.map(item)}</ul>
          </section>
        );
      })}
      {chats.length > 0 && (
        <section>
          <GroupTitle tone="plain" title="Chats" count={chats.length} />
          <ul>{chats.map(item)}</ul>
        </section>
      )}
    </div>
  );
}

function GroupTitle({ tone, title, count }: { tone: "urgent" | "plain"; title: string; count: number }) {
  return (
    <h3
      className={cn(
        "sticky top-0 z-10 flex items-baseline gap-2 border-b bg-background px-4 pt-6 pb-2 text-[15px] font-semibold",
        tone === "urgent" ? "text-orange-600 dark:text-orange-400" : "text-foreground",
      )}
    >
      {title}
      <span className="font-normal text-muted-foreground tabular-nums">{count}</span>
    </h3>
  );
}
