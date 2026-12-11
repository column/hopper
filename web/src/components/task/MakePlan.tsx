import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { Input } from "@/components/ui/input";
import { makePlan, type Row } from "~/api/client";
import { keys } from "~/api/queries";
import { BarRow } from "~/components/action/bar";
import { Action, Actions, ErrorText } from "~/components/requests/common";
import { Field, submitKeys } from "~/chat/fields";
import { useKeys, useModalKeys } from "~/lib/keys";
import { plannable } from "./plan";

// MakePlan turns a queued or coding task into a plan on its ticket, from the
// pane's action bar, below an open card's actions. f opens the confirm;
// onOpen says it is open, so the bar shows only it.
export function MakePlan({ row, shown, onOpen }: { row: Row; shown: boolean; onOpen: (open: boolean) => void }) {
  const [open, setOpenState] = useState(false);
  const setOpen = (v: boolean) => {
    setOpenState(v);
    onOpen(v);
  };
  useEffect(() => () => onOpen(false), []);
  useKeys((e) => {
    if (e.key !== "f" || open || !shown || !plannable(row)) return false;
    setOpen(true);
    return true;
  });
  if (!plannable(row)) return null;
  if (open) return <MakePlanForm row={row} onCancel={() => setOpen(false)} />;
  if (!shown) return null;
  return <BarRow button={<Action keyLabel="f" label="Make it a plan" onClick={() => setOpen(true)} />}>Plan {row.ticket} into tickets under it</BarRow>;
}

function MakePlanForm({ row, onCancel }: { row: Row; onCancel: () => void }) {
  const client = useQueryClient();
  const [note, setNote] = useState("");
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");
  // While it is open the form has the keyboard: an open card's keys don't
  // act behind it.
  useModalKeys((e) => {
    if (e.key !== "Escape" || sending) return false;
    onCancel();
    return true;
  });

  const submit = async () => {
    if (sending) return;
    setSending(true);
    setError("");
    try {
      await makePlan(row.id, note.trim());
      void client.invalidateQueries({ queryKey: keys.view });
      void client.invalidateQueries({ queryKey: keys.task(row.id) });
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      setSending(false);
    }
  };

  return (
    <div className="grid gap-3">
      <p className="text-note text-muted-foreground">
        {row.stage === "coding"
          ? "The agent stops coding when its turn ends, keeps the worktree, and starts the plan doc from what it has found."
          : "The task starts as a plan instead, with the plan skill."}
      </p>
      <Field label="Note (optional)">
        <Input inputSize="sm" autoFocus value={note} onChange={(e) => setNote(e.target.value)} onKeyDown={submitKeys(submit, onCancel)} />
      </Field>
      <Actions className="mt-0">
        <Action keyLabel="⏎" label={sending ? "Making…" : "Make it a plan"} primary disabled={sending} onClick={() => void submit()} />
        <Action keyLabel="esc" label="Cancel" disabled={sending} onClick={onCancel} />
      </Actions>
      {error && <ErrorText className="mt-0">{error}</ErrorText>}
    </div>
  );
}
