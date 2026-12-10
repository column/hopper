import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { closeTask, type Row, type TaskDetail } from "~/api/client";
import { keys } from "~/api/queries";
import { BarRow } from "~/components/action/bar";
import { Action, ErrorText } from "~/components/requests/common";
import { useKeys } from "~/lib/keys";
import { closeDoes } from "./closing";

// CloseTask closes a task with no open PR. x asks; Enter closes, w keeps the
// worktree, esc backs out.
export function CloseTask({ row, detail }: { row: Row; detail: TaskDetail | null }) {
  const client = useQueryClient();
  const [asking, setAsking] = useState(false);
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");
  const removes = detail?.close_removes ?? false;

  const close = async (keep: boolean) => {
    setSending(true);
    setError("");
    try {
      await closeTask(row.id, { keep_worktree: keep });
      setAsking(false);
      void client.invalidateQueries({ queryKey: keys.view });
      void client.invalidateQueries({ queryKey: keys.task(row.id) });
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setSending(false);
    }
  };

  useKeys((e) => {
    if (sending) return false;
    if (!asking) {
      if (e.key !== "x") return false;
      setAsking(true);
      return true;
    }
    if (e.key === "Enter") {
      void close(false);
      return true;
    }
    if (e.key === "w" && removes) {
      void close(true);
      return true;
    }
    if (e.key === "Escape") {
      setAsking(false);
      return true;
    }
    return false;
  });

  if (!asking) {
    return (
      <BarRow button={<Action keyLabel="x" label="Close task" onClick={() => setAsking(true)} />}>
        End this task by hand; you confirm next
      </BarRow>
    );
  }
  return (
    <div className="grid gap-2">
      <BarRow button={<Action keyLabel="⏎" label="Close task" primary disabled={sending} onClick={() => void close(false)} />}>
        {closeDoes(row.ticket, detail?.close_state, removes)}
      </BarRow>
      {removes && (
        <BarRow button={<Action keyLabel="w" label="Keep worktree" disabled={sending} onClick={() => void close(true)} />}>
          {closeDoes(row.ticket, detail?.close_state, false)}; the worktree and branch stay
        </BarRow>
      )}
      <BarRow button={<Action keyLabel="esc" label="Cancel" disabled={sending} onClick={() => setAsking(false)} />}>
        Leave the task open
      </BarRow>
      {error && <ErrorText>{error}</ErrorText>}
    </div>
  );
}
