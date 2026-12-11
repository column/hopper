import { CircleCheck, CircleDashed, CircleDot, CircleSlash, Eye, GitMerge, GitPullRequest, ListTree, type LucideIcon, MessageCircle } from "lucide-react";
import { AnimatePresence, motion } from "motion/react";
import { useEffect, useRef } from "react";
import { cn } from "@/lib/utils";
import type { Row, State } from "~/api/client";
import { isDown, isUp, useKeys } from "~/lib/keys";
import { type StatusGlyph, statusIcon } from "~/components/task/stage";
import { age } from "~/lib/time";
import { openCards, type Parents, queueLines, scrollToShow, stateOrder } from "./order";

const groupTitles: Record<State, string> = { "needs you": "Needs you", working: "Working", waiting: "Waiting" };

interface Props {
  tasks: Row[];
  selectedId: string | null;
  sent: ReadonlySet<string>;
  now: number;
  parents: Parents;
  onSelect: (id: string) => void;
}

const glyphs: Record<StatusGlyph, LucideIcon> = {
  chat: MessageCircle,
  plan: ListTree,
  queued: CircleDashed,
  coding: CircleDot,
  review: Eye,
  pr: GitPullRequest,
  merged: GitMerge,
  landed: CircleCheck,
  closed: CircleSlash,
};

const glyphTones = {
  plain: "text-muted-foreground",
  good: "text-seafoam-600 dark:text-seafoam-300",
  warn: "text-yellow-600 dark:text-yellow-300",
  bad: "text-red-600 dark:text-red-300",
};

// QueueList is the first column: every task and chat once, under its state,
// one line each: an icon for where it stands, its title and how long it has
// waited. Tasks under one parent sit together, indented under their plan or
// the parent's name.
export function QueueList({ tasks, selectedId, sent, now, parents, onSelect }: Props) {
  const listRef = useRef<HTMLDivElement>(null);
  const index = tasks.findIndex((t) => t.id === selectedId);

  // The selected row stays in view as j/k move it or the list reorders,
  // below the sticky group title rather than under it. scrollIntoView does
  // not move this list while its rows animate, so it scrolls the box itself,
  // once the frame is laid out.
  useEffect(() => {
    const frame = requestAnimationFrame(() => {
      const box = listRef.current;
      const row = box?.querySelector<HTMLElement>("li[aria-current]");
      if (!row || !box) return;
      const title = box.querySelector("h3")?.offsetHeight ?? 0;
      box.scrollTop += scrollToShow(row.getBoundingClientRect(), box.getBoundingClientRect(), title);
    });
    return () => cancelAnimationFrame(frame);
  }, [selectedId, tasks]);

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
      <div className="grid gap-1.5 p-4 text-note text-muted-foreground">
        <p>Nothing needs you, is working or is waiting: c starts a chat, n files a task, p shows the parents, l the tickets scheduled for later</p>
        <p className="text-meta text-muted-foreground/70">j/k moves through the queue</p>
      </div>
    );
  }
  const item = (task: Row, nested: boolean) => {
    const card = openCards(task, sent)[0];
    const selected = task.id === selectedId;
    const icon = statusIcon(task, now);
    const Glyph = glyphs[icon.glyph];
    return (
      <motion.li
        key={task.id}
        layout="position"
        initial={{ opacity: 0, height: 0 }}
        animate={{ opacity: 1, height: "auto" }}
        exit={{ opacity: 0, height: 0 }}
        transition={rowMove}
        aria-current={selected || undefined}
        onClick={() => onSelect(task.id)}
        className={cn("cursor-pointer overflow-hidden px-1.5 text-body", nested && "pl-5")}
      >
        <div
          title={icon.label || undefined}
          className={cn(
            "my-px flex items-center gap-2 rounded-lg px-2.5 py-1.5 transition-colors hover:bg-black/[0.035] dark:hover:bg-white/[0.04]",
            selected && "bg-background shadow-xs ring-1 ring-black/[0.06] hover:bg-background dark:bg-white/[0.07] dark:shadow-none dark:ring-white/[0.06] dark:hover:bg-white/[0.07]",
          )}
        >
          <Glyph aria-label={icon.label} className={cn("size-3.5 shrink-0", glyphTones[icon.tone])} />
          <span className="min-w-0 flex-1 truncate">{task.title}</span>
          <span className="shrink-0 text-meta text-muted-foreground tabular-nums">{age(card?.created_at ?? task.since, now)}</span>
        </div>
      </motion.li>
    );
  };
  return (
    <motion.div ref={listRef} layoutScroll className="no-scrollbar min-h-0 flex-1 overflow-y-auto">
      {/* One list, titles among the rows, so a row that changes state is
          the same element and slides to its new group. */}
      <ul className="pb-3">
        <AnimatePresence initial={false}>
          {stateOrder.flatMap((state) => {
            const group = tasks.filter((t) => t.state === state);
            if (group.length === 0) return [];
            return [
              <motion.li key={`group:${state}`} layout="position" initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} transition={rowMove} className="sticky top-0 z-10">
                <GroupTitle tone={state === "needs you" ? "urgent" : "plain"} title={groupTitles[state]} count={group.length} />
              </motion.li>,
              ...queueLines(group, parents).map((line) =>
                line.kind === "task" ? (
                  item(line.row, line.nested)
                ) : (
                  <motion.li
                    key={`parent:${state}:${line.parent.id}`}
                    layout="position"
                    initial={{ opacity: 0 }}
                    animate={{ opacity: 1 }}
                    exit={{ opacity: 0 }}
                    transition={rowMove}
                    className="truncate px-4 pt-1.5 pb-0.5 text-meta text-muted-foreground"
                  >
                    {line.parent.title}
                  </motion.li>
                ),
              ),
            ];
          })}
        </AnimatePresence>
      </ul>
    </motion.div>
  );
}

// rowMove is how a row slides to its new place, folds in as it arrives and
// folds away as it leaves, rather than the list snapping.
const rowMove = { type: "spring", duration: 0.3, bounce: 0 } as const;

function GroupTitle({ tone, title, count }: { tone: "urgent" | "plain"; title: string; count: number }) {
  return (
    <h3
      className={cn(
        "flex items-baseline gap-2 bg-gray-50 px-4 pt-5 pb-1.5 text-body font-semibold dark:bg-sidebar",
        tone === "urgent" ? "text-orange-600 dark:text-orange-400" : "text-foreground",
      )}
    >
      {title}
      <span className="font-normal text-muted-foreground tabular-nums">{count}</span>
    </h3>
  );
}
