import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { Input } from "@/components/ui/input";
import { promote, type Row } from "~/api/client";
import { keys, useParents } from "~/api/queries";
import { BarRow } from "~/components/action/bar";
import { Action, Actions, ErrorText } from "~/components/requests/common";
import { useKeys } from "~/lib/keys";
import { Field, ParentSelect, submitKeys } from "./fields";
import { chatTitle, firstParent, promotion, titleLimit, tracked } from "./parents";

function errorText(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

// ChatActions makes a chat a ticket, from the pane's action bar, while no
// card holds it; Ben writes to its agent in the conversation. onPromoting
// says the form is open, so the bar shows only it.
export function ChatActions({ row, shown, onPromoting }: { row: Row; shown: boolean; onPromoting: (promoting: boolean) => void }) {
  const [promoting, setPromotingState] = useState(false);
  const setPromoting = (v: boolean) => {
    setPromotingState(v);
    onPromoting(v);
  };
  useEffect(() => () => onPromoting(false), []);
  useKeys((e) => {
    if (e.key !== "t" || promoting || !shown) return false;
    setPromoting(true);
    return true;
  });
  if (promoting) return <PromoteForm row={row} onCancel={() => setPromoting(false)} />;
  if (!shown) return null;
  return <BarRow button={<Action keyLabel="t" label="Make it a ticket" onClick={() => setPromoting(true)} />}>File it in Linear and carry on here as a task</BarRow>;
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
    <div className="grid gap-3">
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
