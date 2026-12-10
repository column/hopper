import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useRef, useState } from "react";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "@/lib/utils";
import { ask, type TaskQuestion } from "~/api/client";
import { keys, useTask } from "~/api/queries";
import { ErrorText } from "~/components/requests/common";
import { age } from "~/lib/time";
import { BlockView } from "~/review/Blocks";
import { splitBlocks } from "~/review/markdown";
import {
  askKey,
  firstLine,
  move,
  moveKey,
  newestFirst,
  questionLimit,
  questionToSend,
  type RowState,
  rowState,
  selected,
  sentQuestion,
  unread,
  waitingText,
} from "./asking";

const SEEN_KEY = "hopper-ask-seen";
const SEEN_LIMIT = 500;

// useSeen is the questions whose answers Ben has opened, kept in the
// browser so a dot marks an answer until he opens it.
function useSeen(): [ReadonlySet<string>, (id: string) => void] {
  const [seen, setSeen] = useState<ReadonlySet<string>>(() => {
    try {
      return new Set(JSON.parse(localStorage.getItem(SEEN_KEY) ?? "[]") as string[]);
    } catch {
      return new Set();
    }
  });
  const mark = (id: string) =>
    setSeen((s) => {
      if (s.has(id)) return s;
      const next = [...s, id].slice(-SEEN_LIMIT);
      localStorage.setItem(SEEN_KEY, JSON.stringify(next));
      return new Set(next);
    });
  return [seen, mark];
}

// AskTab is Ben's questions to the task's coder: the ask box and the
// questions, newest first, on the left, and the selected question with its
// rendered answer on the right. With no questions yet it is only the ask box,
// and reports its height so the pane can shrink to it. It stays mounted while
// another tab shows, so a question being written is kept.
export function AskTab({
  taskId,
  active,
  focusToken,
  onEmptyHeight,
}: {
  taskId: string;
  active: boolean;
  // focusToken changes when Ben clicks the tab or presses q: the box takes the cursor.
  focusToken: number;
  onEmptyHeight?: (px: number) => void;
}) {
  const detail = useTask(taskId).data;
  const list = useMemo(() => newestFirst(detail?.task.id === taskId ? (detail.questions ?? []) : []), [detail, taskId]);
  const [pickedId, setPickedId] = useState<string | null>(null);
  const [sent, setSent] = useState<{ before: ReadonlySet<string>; text: string } | null>(null);
  const [seen, markSeen] = useSeen();
  const current = selected(list, pickedId);

  useEffect(() => {
    setPickedId(null);
    setSent(null);
  }, [taskId]);

  useEffect(() => {
    if (!sent) return;
    const q = sentQuestion(list, sent.before, sent.text);
    if (!q) return;
    setPickedId(q.id);
    setSent(null);
  }, [list, sent]);

  useEffect(() => {
    if (active && current?.state === "answered") markSeen(current.id);
  }, [active, current?.id, current?.state]);

  const empty = list.length === 0;
  const root = useRef<HTMLDivElement>(null);
  const report = useRef(onEmptyHeight);
  report.current = onEmptyHeight;
  useEffect(() => {
    const el = root.current;
    if (!el || !empty || !active) return;
    const observer = new ResizeObserver(() => report.current?.(el.offsetHeight));
    observer.observe(el);
    return () => observer.disconnect();
  }, [empty, active]);

  return (
    <div ref={root} className={cn("flex min-h-0 border-t", empty ? "shrink-0" : "flex-1")} hidden={!active}>
      <div className={cn("flex shrink-0 flex-col", empty ? "w-full" : "w-[340px] min-w-[260px] border-r")}>
        <AskBox taskId={taskId} first={empty} focus={active ? focusToken : null} onSent={(text) => setSent({ before: new Set(list.map((q) => q.id)), text })} />
        <QuestionList list={list} current={current} seen={seen} onPick={setPickedId} />
      </div>
      {!empty && (
        <div className="no-scrollbar min-w-0 flex-1 overflow-y-auto px-5 py-3">
          {current && <QuestionView key={current.id} q={current} />}
        </div>
      )}
    </div>
  );
}

const stateLabel: Record<RowState, string> = { waiting: "waiting", reminded: "reminded", answered: "answered" };
const stateTone: Record<RowState, string> = {
  waiting: "text-muted-foreground",
  reminded: "text-yellow-700 dark:text-yellow-500",
  answered: "text-green-700 dark:text-green-500",
};

function QuestionList({
  list,
  current,
  seen,
  onPick,
}: {
  list: TaskQuestion[];
  current: TaskQuestion | undefined;
  seen: ReadonlySet<string>;
  onPick: (id: string) => void;
}) {
  const rowRef = useRef<HTMLLIElement>(null);
  useEffect(() => {
    rowRef.current?.scrollIntoView({ block: "nearest" });
  }, [current?.id]);
  if (list.length === 0) return null;
  const now = Date.now();
  return (
    <ol
      aria-label="Questions"
      tabIndex={0}
      className="no-scrollbar min-h-0 flex-1 overflow-y-auto py-1 outline-none"
      onKeyDown={(e) => {
        const delta = moveKey(e.key);
        if (delta === 0 || e.metaKey || e.ctrlKey || e.altKey) return;
        e.preventDefault();
        const id = move(list, current?.id, delta);
        if (id) onPick(id);
      }}
    >
      {list.map((q) => {
        const state = rowState(q);
        const isCurrent = q.id === current?.id;
        return (
          <li key={q.id} ref={isCurrent ? rowRef : undefined}>
            <button
              type="button"
              aria-current={isCurrent || undefined}
              className={cn(
                "grid w-full cursor-pointer grid-cols-[8px_1fr_auto] items-baseline gap-x-2 px-3 py-1.5 text-left text-[13px]",
                isCurrent ? "bg-gray-100 dark:bg-white/[0.07]" : "hover:bg-gray-50 dark:hover:bg-white/[0.03]",
              )}
              onClick={(e) => {
                onPick(q.id);
                // Safari does not focus a clicked button; j/k need the list focused.
                e.currentTarget.closest("ol")?.focus();
              }}
            >
              <span className={cn("size-1.5 self-center rounded-full", unread(q, seen) && "bg-blue-500")} aria-label={unread(q, seen) ? "unread answer" : undefined} />
              <span className="truncate">{firstLine(q.text)}</span>
              <span className="text-[11px] text-muted-foreground tabular-nums">{age(q.asked_at, now)}</span>
              <span />
              <span className={cn("text-[11px]", stateTone[state])}>{stateLabel[state]}</span>
            </button>
          </li>
        );
      })}
    </ol>
  );
}

function QuestionView({ q }: { q: TaskQuestion }) {
  const blocks = useMemo(() => splitBlocks(q.answer ?? ""), [q.answer]);
  const now = Date.now();
  return (
    <article className="grid max-w-[820px] gap-3">
      <div>
        <p className="mb-1 text-[11px] text-muted-foreground">
          You asked · {age(q.asked_at, now)}
        </p>
        <p className="text-[14px] font-medium whitespace-pre-wrap [overflow-wrap:anywhere]">{q.text}</p>
      </div>
      {q.state === "answered" && q.answer ? (
        <div className="text-[13px] leading-relaxed">
          <p className="mb-1.5 text-[11px] text-muted-foreground">Agent answered{q.answered_at && ` · ${age(q.answered_at, now)}`}</p>
          <div className="grid gap-2">
            {blocks.map((b, i) => (
              <BlockView key={i} block={b} />
            ))}
          </div>
        </div>
      ) : (
        <p className="flex items-center gap-2 text-[13px] text-muted-foreground">
          <span className="size-1.5 animate-pulse rounded-full bg-blue-500" aria-hidden />
          {waitingText(q)}
        </p>
      )}
    </article>
  );
}

// AskBox is where Ben writes a question; first is before his first one.
// A new focus value while the tab shows puts the cursor in the box.
function AskBox({ taskId, first, focus, onSent }: { taskId: string; first: boolean; focus: number | null; onSent: (text: string) => void }) {
  const client = useQueryClient();
  const box = useRef<HTMLTextAreaElement>(null);
  useEffect(() => {
    if (focus) box.current?.focus();
  }, [focus]);
  const [text, setText] = useState("");
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    setText("");
    setError("");
  }, [taskId]);

  const send = async () => {
    const q = questionToSend(text);
    if (!q || sending) return;
    setSending(true);
    setError("");
    try {
      await ask(taskId, q);
      setText("");
      onSent(q);
      void client.invalidateQueries({ queryKey: keys.task(taskId) });
      void client.invalidateQueries({ queryKey: keys.view });
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setSending(false);
    }
  };

  return (
    <div className={cn("shrink-0 px-3 pt-2.5 pb-2", !first && "border-b")}>
      <Textarea
        aria-label="Ask the agent"
        placeholder="Ask the agent a question"
        autoGrow
        rows={1}
        maxLength={questionLimit}
        ref={box}
        value={text}
        readOnly={sending}
        onChange={(e) => setText(e.target.value)}
        onKeyDown={(e) => {
          const action = askKey({ key: e.key, shiftKey: e.shiftKey, isComposing: e.nativeEvent.isComposing });
          if (!action) return;
          e.preventDefault();
          if (action === "send") void send();
          else e.currentTarget.blur();
        }}
      />
      <p className="mt-1 text-[11px] text-muted-foreground">
        {first ? "⏎ asks · ⇧⏎ new line · q jumps here · the agent answers here and carries on with its work" : "⏎ asks · ⇧⏎ new line · q jumps here · j/k moves"}
      </p>
      {error && <ErrorText>{error}</ErrorText>}
    </div>
  );
}
