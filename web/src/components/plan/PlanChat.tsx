import { useQueryClient } from "@tanstack/react-query";
import { ChevronRight } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "@/lib/utils";
import { type Row, type Said, say } from "~/api/client";
import { keys } from "~/api/queries";
import { textLimit } from "~/chat/parents";
import { ErrorText } from "~/components/requests/common";
import { useKeys } from "~/lib/keys";
import { age } from "~/lib/time";
import { BlockView } from "~/review/Blocks";
import { splitBlocks } from "~/review/markdown";
import { hopperLine } from "./since";

interface Props {
  row: Row;
  said: Said[] | null;
  now: number;
}

// PlanChat is Ben's conversation with the plan agent, in its own session:
// what he wrote, what the agent said at the end of each turn, and hopper's
// messages that woke it, one line each; newest at the bottom, over the box
// he writes in.
export function PlanChat({ row, said, now }: Props) {
  const [sending, setSending] = useState<string | null>(null);
  const thread = useMemo(() => {
    const t = [...(said ?? [])];
    if (sending && !t.some((s) => s.by === "ben" && s.body === sending)) t.push({ id: "sending", by: "ben", body: sending, at: "", queued: true });
    return t;
  }, [said, sending]);
  const scroller = useRef<HTMLDivElement>(null);
  const last = thread.at(-1)?.id;
  useEffect(() => {
    const el = scroller.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, [last, thread.length]);
  const open = !row.closed_at;
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="shrink-0 border-b px-5 pt-5 pb-3">
        <h3 className="text-body font-medium">Plan agent</h3>
      </div>
      <div ref={scroller} className="no-scrollbar min-h-0 flex-1 overflow-y-auto px-5 pt-4 pb-4">
        {said && thread.length === 0 && <p className="text-note text-muted-foreground">Write to the plan agent below. What it says at the end of each turn shows here.</p>}
        <div className="grid gap-4">
          {thread.map((s) => (s.by === "ben" ? <BenSaid key={s.id} said={s} now={now} /> : s.by === "hopper" ? <HopperSaid key={s.id} said={s} now={now} /> : <AgentSaid key={s.id} said={s} now={now} />))}
        </div>
      </div>
      {open && <MessageBox row={row} waiting={thread.some((s) => s.by === "ben" && s.queued)} onSending={setSending} />}
    </div>
  );
}

function BenSaid({ said, now }: { said: Said; now: number }) {
  return (
    <article className="grid justify-items-end">
      <p className="max-w-[90%] rounded-lg bg-gray-50 px-3 py-2 text-body leading-relaxed whitespace-pre-wrap [overflow-wrap:anywhere] dark:bg-white/[0.06]">{said.body}</p>
      <p className="mt-1 flex items-center gap-1.5 text-mini text-muted-foreground">
        {said.queued && <span className="size-1.5 animate-pulse rounded-full bg-blue-500" aria-hidden />}
        {said.queued ? "Waiting for the agent" : `You · ${age(said.at, now)}`}
      </p>
    </article>
  );
}

function AgentSaid({ said, now }: { said: Said; now: number }) {
  const blocks = useMemo(() => splitBlocks(said.body), [said.body]);
  return (
    <article className="min-w-0 text-body leading-relaxed">
      <div className="grid gap-2 [overflow-wrap:anywhere]">
        {blocks.map((b, i) => (
          <BlockView key={i} block={b} />
        ))}
      </div>
      <p className="mt-1.5 text-mini text-muted-foreground">Agent · {age(said.at, now)}</p>
    </article>
  );
}

// HopperSaid is hopper's message that started a turn: one muted line, its
// full text behind a click.
function HopperSaid({ said, now }: { said: Said; now: number }) {
  const [open, setOpen] = useState(false);
  return (
    <article className="min-w-0 text-meta text-muted-foreground">
      <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="flex w-full min-w-0 items-baseline gap-1.5 text-left hover:text-foreground">
        <ChevronRight className={cn("relative top-[2px] size-3 shrink-0 transition-transform", open && "rotate-90")} aria-hidden />
        <span className="shrink-0">hopper:</span>
        <span className={cn("min-w-0", !open && "truncate")}>{hopperLine(said)}</span>
        <span className="ml-auto shrink-0 tabular-nums">{age(said.at, now)}</span>
      </button>
      {open && <p className="mt-1.5 ml-[18px] whitespace-pre-wrap [overflow-wrap:anywhere]">{said.body}</p>}
    </article>
  );
}

// drafts keeps what Ben has written but not sent, by plan, while he is on
// another page.
const drafts = new Map<string, string>();

// MessageBox is where Ben writes to the plan agent; / puts him there.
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

  useKeys((e) => {
    if (e.key !== "/") return false;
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
    <div className="shrink-0 border-t px-5 pt-3 pb-3">
      <Textarea
        ref={box}
        aria-label="Message the plan agent"
        placeholder="Message the plan agent (/)"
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
      <p className="mt-1.5 text-meta text-muted-foreground">⏎ sends · ⇧⏎ new line{waiting && " · queued until the agent's turn is free"}</p>
      {error && <ErrorText>{error}</ErrorText>}
    </div>
  );
}
