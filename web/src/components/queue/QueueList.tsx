import { MessageCircle } from "lucide-react";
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
  selectedId: string | null;
  sent: ReadonlySet<string>;
  now: number;
  onSelect: (id: string) => void;
}

// QueueList is the first column: every task and chat once, under its state;
// a chat is marked with its icon.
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

  if (tasks.length === 0) {
    return (
      <div className="grid gap-1.5 p-4 text-[13px] text-muted-foreground">
        <p>Nothing yet: c starts a chat, n files a task, p shows the parents</p>
        <p className="text-[12px] text-muted-foreground/70">j/k moves through the queue</p>
      </div>
    );
  }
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
        <div className="flex items-start gap-3">
          <span className="flex min-w-0 flex-1 items-start gap-1.5">
            {task.kind === "chat" && <MessageCircle aria-label="Chat" className="mt-[3px] size-3.5 shrink-0 text-muted-foreground" />}
            <span className="line-clamp-2 break-words">{task.title}</span>
          </span>
          <span className="shrink-0 pt-px text-[12px] text-muted-foreground tabular-nums">{age(card?.created_at ?? task.since, now)}</span>
        </div>
        <div className="flex min-w-0 items-center gap-2">
          {task.ticket && <span className="shrink-0 text-[12px] text-muted-foreground tabular-nums">{task.ticket}</span>}
          <StageChip row={task} now={now} className="min-w-0" />
        </div>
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
