import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { Input } from "@/components/ui/input";
import { promote, type Row } from "~/api/client";
import { keys, useParents } from "~/api/queries";
import { Action, Actions, ErrorText } from "~/components/requests/common";
import { useKeys } from "~/lib/keys";
import { Field, ParentSelect, submitKeys } from "./fields";
import { chatTitle, firstParent, promotion, titleLimit, tracked } from "./parents";

function errorText(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

// ChatActions makes a chat a ticket; Ben writes to its agent in the
// conversation. Its t leaves a question card's t alone.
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
