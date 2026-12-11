import { useQueryClient } from "@tanstack/react-query";
import { Check, Circle, CircleDot, Minus } from "lucide-react";
import { AnimatePresence, motion } from "motion/react";
import { useState } from "react";
import { Input } from "@/components/ui/input";
import { addTodo, type Brief as BriefShape, type Clip, type Todo } from "~/api/client";
import { keys } from "~/api/queries";
import { ErrorText } from "~/components/requests/common";
import { cn } from "@/lib/utils";
import { BlockView } from "~/review/Blocks";
import { splitBlocks } from "~/review/markdown";
import { Clips } from "./Clips";

const ITEM = "flex gap-2 [overflow-wrap:anywhere]";
const ICON = "mt-[3px] size-3.5 shrink-0";

// Text is a goal or status, rendered with the review surface's safe reader,
// so no HTML an agent writes reaches the page.
function Text({ title, children }: { title: string; children: string }) {
  if (!children) return null;
  return (
    <div className="mt-4 first:mt-0">
      <h3 className="mb-1 text-meta text-muted-foreground">{title}</h3>
      <div className="grid gap-1 text-body [overflow-wrap:anywhere]">
        {splitBlocks(children).map((b) => (
          <BlockView key={b.from} block={b} />
        ))}
      </div>
    </div>
  );
}

const stateNames: Record<Todo["state"], string> = {
  not_started: "Not started",
  in_progress: "In progress",
  done: "Done",
  dropped: "Dropped",
};

function TodoIcon({ state }: { state: Todo["state"] }) {
  switch (state) {
    case "in_progress":
      return (
        <CircleDot
          className={cn(ICON, "text-blue-600 dark:text-blue-400")}
          strokeWidth={2}
          aria-label="In progress"
        />
      );
    case "done":
      return (
        <Check
          className={cn(ICON, "text-green-600 dark:text-green-500")}
          aria-label="Done"
        />
      );
    case "dropped":
      return (
        <Minus className={cn(ICON, "text-gray-400")} aria-label="Dropped" />
      );
    default:
      return (
        <Circle
          className={cn(ICON, "text-gray-400")}
          strokeWidth={1.5}
          aria-label="Not started"
        />
      );
  }
}

// Todos is the task's steps in the order they were added, each with its
// state. A dropped one stays, struck through, with why. The list stays
// mounted while it is empty, so the first todo fades in like the rest.
function Todos({ todos }: { todos: Todo[] }) {
  return (
    <ul className="grid gap-1 text-note">
      <AnimatePresence initial={false}>
        {todos.map((t) => (
          <motion.li
            key={t.id}
            layout="position"
            initial={{ opacity: 0, y: 3 }}
            animate={{ opacity: 1, y: 0 }}
            exit={{ opacity: 0 }}
            transition={{ duration: 0.18, ease: "easeOut" }}
            className={ITEM}
            title={stateNames[t.state] + (t.note ? `: ${t.note}` : "")}
          >
            <TodoIcon state={t.state} />
            <span
              className={cn(
                t.state === "in_progress" && "font-medium",
                t.state === "done" && "text-muted-foreground",
                t.state === "dropped" && "text-muted-foreground line-through",
              )}
            >
              {t.text}
              {t.by === "ben" && (
                <span className="ml-1.5 text-mini text-muted-foreground">
                  you
                </span>
              )}
            </span>
          </motion.li>
        ))}
      </AnimatePresence>
    </ul>
  );
}

// LegacyLists are the lists a brief held before todos were records, for a
// task whose agent wrote them then.
function LegacyLists({ todo, done }: { todo: string[]; done: string[] }) {
  return (
    <ul className="grid gap-1 text-note">
      {todo.map((item, i) => (
        <li key={`t${i}`} className={ITEM}>
          <Circle className={cn(ICON, "text-gray-400")} strokeWidth={1.5} />
          {item}
        </li>
      ))}
      {done.map((item, i) => (
        <li key={`d${i}`} className={cn(ITEM, "text-muted-foreground")}>
          <Check className={cn(ICON, "text-green-600 dark:text-green-500")} />
          {item}
        </li>
      ))}
    </ul>
  );
}

// AddTodo takes a todo from Ben; the daemon tells the task's agent.
function AddTodo({ taskId }: { taskId: string }) {
  const client = useQueryClient();
  const [text, setText] = useState("");
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");
  const submit = async () => {
    const t = text.trim();
    if (!t || sending) return;
    setSending(true);
    setError("");
    try {
      await addTodo(taskId, t);
      setText("");
      await Promise.all([
        client.invalidateQueries({ queryKey: keys.task(taskId) }),
        client.invalidateQueries({ queryKey: keys.view }),
      ]);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setSending(false);
    }
  };
  return (
    <div className="mt-2">
      <Input
        inputSize="sm"
        aria-label="Add a todo"
        placeholder="Add a todo for the agent…"
        maxLength={120}
        value={text}
        disabled={sending}
        onChange={(e) => setText(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Enter") {
            e.preventDefault();
            void submit();
          }
          if (e.key === "Escape") (e.target as HTMLInputElement).blur();
        }}
      />
      {error && <ErrorText>{error}</ErrorText>}
    </div>
  );
}

interface Props {
  taskId: string;
  brief: BriefShape | null;
  todos: Todo[];
  clips: Clip[];
  // open is whether the task takes new todos: it is not closed.
  open: boolean;
  shown: Set<string>;
}

// Brief is the task's goal, the text its agents left for Ben to copy, and its
// todos, each not started, in progress or done. shown holds text a card already shows; the brief leaves out a status
// that is a card's summary.
export function Brief({ taskId, brief, todos, clips, open, shown }: Props) {
  const legacy =
    todos.length === 0 &&
    ((brief?.todo?.length ?? 0) > 0 || (brief?.done?.length ?? 0) > 0);
  if (!brief?.goal && !brief?.status && todos.length === 0 && clips.length === 0 && !legacy && !open)
    return null;
  return (
    <div>
      {brief?.stale && (
        <p className="mb-2 text-note text-yellow-700 dark:text-yellow-500">
          Brief not updated last turn
        </p>
      )}
      {brief && <Text title="Goal">{brief.goal}</Text>}
      {brief && !shown.has(brief.status) && (
        <Text title="Status">{brief.status}</Text>
      )}
      <Clips taskId={taskId} clips={clips} />
      <div className="mt-4 first:mt-0">
        <h3 className="mb-1.5 text-meta text-muted-foreground">Todos</h3>
        {legacy ? (
          <LegacyLists todo={brief?.todo ?? []} done={brief?.done ?? []} />
        ) : (
          <Todos todos={todos} />
        )}
        {open && <AddTodo taskId={taskId} />}
      </div>
    </div>
  );
}
