import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useRef, useState } from "react";
import { Textarea } from "@/components/ui/textarea";
import { ask, type TaskQuestion } from "~/api/client";
import { keys, useTask } from "~/api/queries";
import { ErrorText } from "~/components/requests/common";
import { age } from "~/lib/time";
import { BlockView } from "~/review/Blocks";
import { splitBlocks } from "~/review/markdown";
import { askKey, questionLimit, questionToSend, waitingText } from "./asking";

// AskTab is Ben's questions to the task's coder and its answers, newest last,
// with a box to ask the next one. Answers are markdown, rendered as elements.
// It stays mounted while another tab shows, so a question being written is
// kept.
export function AskTab({ taskId, active }: { taskId: string; active: boolean }) {
  const detail = useTask(taskId).data;
  const questions = detail?.task.id === taskId ? (detail.questions ?? []) : [];
  const list = useRef<HTMLDivElement>(null);
  const answeredCount = questions.filter((q) => q.state === "answered").length;

  useEffect(() => {
    const el = list.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, [questions.length, answeredCount, active]);

  const now = Date.now();
  return (
    <div className="flex min-h-0 flex-1 flex-col" hidden={!active}>
      <div ref={list} className="no-scrollbar min-h-0 flex-1 overflow-y-auto px-1">
        {questions.length === 0 ? (
          <p className="pt-6 text-center text-[13px] text-muted-foreground">
            Ask the task's agent a question. It answers here, and carries on with its work.
          </p>
        ) : (
          <ol className="grid gap-4 pb-3">
            {questions.map((q) => (
              <QA key={q.id} q={q} now={now} />
            ))}
          </ol>
        )}
      </div>
      <AskBox taskId={taskId} />
    </div>
  );
}

function QA({ q, now }: { q: TaskQuestion; now: number }) {
  return (
    <li className="grid gap-2">
      <div className="ml-auto max-w-[85%] rounded-lg bg-gray-100 px-3 py-2 text-[13px] whitespace-pre-wrap [overflow-wrap:anywhere] dark:bg-white/[0.07]">
        {q.text}
        <span className="mt-1 block text-right text-[11px] text-muted-foreground">
          {q.id} · {age(q.asked_at, now)}
        </span>
      </div>
      {q.state === "answered" && q.answer ? (
        <Answer text={q.answer} at={q.answered_at ? age(q.answered_at, now) : ""} />
      ) : (
        <p className="flex items-center gap-2 text-[13px] text-muted-foreground">
          <span className="size-1.5 animate-pulse rounded-full bg-blue-500" aria-hidden />
          {waitingText(q)}
        </p>
      )}
    </li>
  );
}

function Answer({ text, at }: { text: string; at: string }) {
  const blocks = useMemo(() => splitBlocks(text), [text]);
  return (
    <div className="max-w-[85%] text-[13px] leading-relaxed">
      <div className="grid gap-1.5">
        {blocks.map((b, i) => (
          <BlockView key={i} block={b} />
        ))}
      </div>
      {at && <p className="mt-1 text-[11px] text-muted-foreground">Agent · {at}</p>}
    </div>
  );
}

function AskBox({ taskId }: { taskId: string }) {
  const client = useQueryClient();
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
      void client.invalidateQueries({ queryKey: keys.task(taskId) });
      void client.invalidateQueries({ queryKey: keys.view });
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setSending(false);
    }
  };

  return (
    <div className="shrink-0 border-t px-1 pt-2">
      <Textarea
        aria-label="Ask the agent"
        placeholder="Ask the agent a question"
        autoGrow
        rows={1}
        maxLength={questionLimit}
        value={text}
        disabled={sending}
        onChange={(e) => setText(e.target.value)}
        onKeyDown={(e) => {
          const action = askKey({ key: e.key, shiftKey: e.shiftKey, isComposing: e.nativeEvent.isComposing });
          if (!action) return;
          e.preventDefault();
          if (action === "send") void send();
          else e.currentTarget.blur();
        }}
      />
      <p className="mt-1 text-[12px] text-muted-foreground">⏎ asks · ⇧⏎ new line · it reaches the agent when its turn is free</p>
      {error && <ErrorText>{error}</ErrorText>}
    </div>
  );
}
