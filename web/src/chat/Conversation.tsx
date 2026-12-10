import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useRef, useState } from "react";
import { Textarea } from "@/components/ui/textarea";
import { type Row, type Said, say } from "~/api/client";
import { keys } from "~/api/queries";
import { ErrorText } from "~/components/requests/common";
import { StageChip } from "~/components/task/StageChip";
import { useKeys } from "~/lib/keys";
import { age } from "~/lib/time";
import { BlockView } from "~/review/Blocks";
import { splitBlocks } from "~/review/markdown";
import { textLimit } from "./parents";
import { shownThread, waitingOnAgent } from "./thread";

interface Props {
  row: Row;
  said: Said[] | null;
  error: string | null;
  now: number;
}

// Conversation is a chat's middle: Ben's messages and what the agent said at
// the end of each turn, newest at the bottom, over the box Ben writes in.
export function Conversation({ row, said, error, now }: Props) {
  const [sending, setSending] = useState<string | null>(null);
  const thread = useMemo(() => shownThread(said ?? [], sending), [said, sending]);
  const scroller = useRef<HTMLDivElement>(null);
  const last = thread.at(-1)?.id;

  useEffect(() => {
    const el = scroller.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, [last, thread.length]);

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div ref={scroller} className="no-scrollbar min-h-0 flex-1 overflow-y-auto px-6 pt-5 pb-4">
        <h2 className="text-[20px] leading-[1.2] font-medium tracking-[-0.022em] text-blue-800 [overflow-wrap:anywhere] dark:text-white">{row.title}</h2>
        <StageChip row={row} now={now} className="mt-2" />
        {error && <ErrorText>{error}</ErrorText>}
        {said && thread.length === 0 && (
          <p className="mt-6 text-[13px] text-muted-foreground">Write to the agent below. What it says at the end of each turn shows here.</p>
        )}
        <div className="mt-5 grid gap-5">
          {thread.map((s) => (s.by === "ben" ? <BenSaid key={s.id} said={s} now={now} /> : <AgentSaid key={s.id} said={s} now={now} />))}
        </div>
      </div>
      <MessageBox row={row} waiting={waitingOnAgent(thread)} onSending={setSending} />
    </div>
  );
}

function BenSaid({ said, now }: { said: Said; now: number }) {
  return (
    <article className="grid justify-items-end">
      <p className="max-w-[85%] rounded-lg bg-gray-50 px-3 py-2 text-[14px] leading-relaxed whitespace-pre-wrap [overflow-wrap:anywhere] dark:bg-white/[0.06]">
        {said.body}
      </p>
      <p className="mt-1 flex items-center gap-1.5 text-[11px] text-muted-foreground">
        {said.queued && <span className="size-1.5 animate-pulse rounded-full bg-blue-500" aria-hidden />}
        {said.queued ? "Waiting for the agent" : `You · ${age(said.at, now)}`}
      </p>
    </article>
  );
}

function AgentSaid({ said, now }: { said: Said; now: number }) {
  const blocks = useMemo(() => splitBlocks(said.body), [said.body]);
  return (
    <article className="max-w-[820px] text-[14px] leading-relaxed">
      <div className="grid gap-2">
        {blocks.map((b, i) => (
          <BlockView key={i} block={b} />
        ))}
      </div>
      <p className="mt-1.5 text-[11px] text-muted-foreground">Agent · {age(said.at, now)}</p>
    </article>
  );
}

// drafts keeps what Ben has written but not sent, by chat, while a doc of the
// chat takes the box's place.
const drafts = new Map<string, string>();

// fresh holds the chats Ben just started, whose box takes the keyboard once
// it shows.
const fresh = new Set<string>();

// focusWhenShown puts Ben in a new chat's message box as soon as it shows.
export function focusWhenShown(id: string) {
  fresh.add(id);
}

// MessageBox is where Ben writes to the chat's agent; c or m puts him there.
function MessageBox({ row, waiting, onSending }: { row: Row; waiting: boolean; onSending: (text: string | null) => void }) {
  const client = useQueryClient();
  const box = useRef<HTMLTextAreaElement>(null);
  const [text, setDraft] = useState(() => drafts.get(row.id) ?? "");
  const setText = (t: string) => {
    setDraft(t);
    if (t) drafts.set(row.id, t);
    else drafts.delete(row.id);
  };
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (fresh.delete(row.id)) box.current?.focus();
  }, [row.id]);

  useKeys((e) => {
    if (e.key !== "c" && e.key !== "m") return false;
    box.current?.focus();
    return true;
  });

  const send = async () => {
    const body = text.trim();
    if (!body || busy) return;
    setBusy(true);
    setError("");
    onSending(body);
    try {
      await say(row.id, body);
      setText("");
      await client.invalidateQueries({ queryKey: keys.task(row.id) });
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      onSending(null);
      setBusy(false);
    }
  };

  return (
    <div className="shrink-0 border-t px-6 pt-3 pb-3">
      <Textarea
        ref={box}
        aria-label="Message the agent"
        placeholder="Message the agent (c)"
        autoGrow
        maxLength={textLimit}
        value={text}
        disabled={busy}
        onChange={(e) => setText(e.target.value)}
        onKeyDown={(e) => {
          if (e.nativeEvent.isComposing) return;
          if (e.key === "Escape") {
            e.preventDefault();
            e.currentTarget.blur();
          } else if (e.key === "Enter" && !e.shiftKey) {
            e.preventDefault();
            void send();
          }
        }}
      />
      <p className="mt-1.5 text-[12px] text-muted-foreground">
        ⏎ sends · ⇧⏎ new line · esc leaves the box{waiting && " · queued for the agent; it reads it when its turn is free"}
      </p>
      {error && <ErrorText>{error}</ErrorText>}
    </div>
  );
}
