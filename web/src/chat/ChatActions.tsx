import { useQueryClient } from "@tanstack/react-query";
import { useRef, useState } from "react";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { promote, type Row, say } from "~/api/client";
import { keys, useParents } from "~/api/queries";
import { Action, Actions, ErrorText } from "~/components/requests/common";
import { useKeys } from "~/lib/keys";
import { Field, ParentSelect, submitKeys } from "./fields";
import { chatTitle, firstParent, promotion, textLimit, titleLimit, tracked } from "./parents";

function errorText(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

// ChatActions is what Ben does in a chat: write to its agent, or make it a
// ticket. Its t leaves a question card's t alone.
export function ChatActions({ row }: { row: Row }) {
  const [promoting, setPromoting] = useState(false);
  const carded = row.requests.length > 0;
  useKeys((e) => {
    if (e.key !== "t" || promoting || carded) return false;
    setPromoting(true);
    return true;
  });
  return (
    <div className="grid gap-6 px-6 pt-5 pb-6">
      <MessageBox row={row} />
      {promoting ? (
        <PromoteForm row={row} onCancel={() => setPromoting(false)} />
      ) : (
        <div className="flex items-center gap-3">
          <Action keyLabel={carded ? undefined : "t"} label="Make it a ticket" onClick={() => setPromoting(true)} />
          <p className="text-[13px] text-muted-foreground">File it in Linear and carry on here as a task</p>
        </div>
      )}
    </div>
  );
}

function MessageBox({ row }: { row: Row }) {
  const box = useRef<HTMLTextAreaElement>(null);
  const [text, setText] = useState("");
  const [sending, setSending] = useState(false);
  const [status, setStatus] = useState<{ error: boolean; text: string } | null>(null);

  useKeys((e) => {
    if (e.key !== "m") return false;
    box.current?.focus();
    return true;
  });

  const send = async () => {
    const body = text.trim();
    if (!body || sending) return;
    setSending(true);
    setStatus(null);
    try {
      await say(row.id, body);
      setText("");
      setStatus({ error: false, text: "Queued for the agent; it reads it when its turn is free." });
    } catch (e) {
      setStatus({ error: true, text: errorText(e) });
    } finally {
      setSending(false);
    }
  };

  return (
    <div>
      <Textarea
        ref={box}
        aria-label="Message the agent"
        placeholder="Message the agent (m)"
        autoGrow
        maxLength={textLimit}
        value={text}
        disabled={sending}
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
      <p className="mt-1.5 text-[12px] text-muted-foreground">⏎ sends · ⇧⏎ new line · esc leaves the box</p>
      {status && (status.error ? <ErrorText>{status.text}</ErrorText> : <p className="mt-2 text-[13px] text-muted-foreground">{status.text}</p>)}
    </div>
  );
}

function PromoteForm({ row, onCancel }: { row: Row; onCancel: () => void }) {
  const client = useQueryClient();
  const parents = tracked(useParents().data ?? []);
  const [title, setTitle] = useState(() => chatTitle(row));
  const [parentId, setParentId] = useState("");
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");
  const chosen = parentId || firstParent(parents, row);
  const parent = parents.find((p) => p.id === chosen);

  const submit = async () => {
    if (!parent || !title.trim() || sending) return;
    setSending(true);
    setError("");
    try {
      await promote(row.id, promotion(title.trim(), parent));
      void client.invalidateQueries({ queryKey: keys.view });
      void client.invalidateQueries({ queryKey: keys.task(row.id) });
    } catch (e) {
      setError(errorText(e));
      setSending(false);
    }
  };

  return (
    <div className="grid gap-3 rounded-lg border p-4">
      <p className="text-[13px] text-muted-foreground">
        Files the issue In Progress, checks out its branch in this chat's worktree, and makes the chat a task in coding. The agent is told
        to carry on with the code skill.
      </p>
      <Field label="Title">
        <Input inputSize="sm" autoFocus maxLength={titleLimit} value={title} onChange={(e) => setTitle(e.target.value)} onKeyDown={submitKeys(submit, onCancel)} />
      </Field>
      <Field label="Under">
        <ParentSelect parents={parents} value={chosen} onChange={setParentId} />
      </Field>
      <Actions className="mt-0">
        <Action keyLabel="⏎" label={sending ? "Filing…" : "Make it a ticket"} primary disabled={!parent || !title.trim() || sending} onClick={() => void submit()} />
        <Action keyLabel="esc" label="Cancel" disabled={sending} onClick={onCancel} />
      </Actions>
      {error && <ErrorText className="mt-0">{error}</ErrorText>}
    </div>
  );
}
