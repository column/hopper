import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { type Row, resumeTask } from "~/api/client";
import { keys } from "~/api/queries";
import { ErrorText } from "~/components/requests/common";
import { age } from "~/lib/time";

// Paused shows a paused ticket's reason, and resumes it with a note its agent
// reads first.
export function Paused({ row, now }: { row: Row; now: number }) {
  const client = useQueryClient();
  const [note, setNote] = useState("");
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");
  if (!row.paused_at) return null;
  const resume = async () => {
    setSending(true);
    setError("");
    try {
      await resumeTask(row.id, note.trim());
      setNote("");
      void client.invalidateQueries({ queryKey: keys.view });
      void client.invalidateQueries({ queryKey: keys.task(row.id) });
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setSending(false);
    }
  };
  return (
    <div className="border-b px-6 pt-5 pb-6">
      <h3 className="mb-1 text-meta text-amber-700 dark:text-amber-400">Paused · {age(row.paused_at, now)}</h3>
      <p className="text-note [overflow-wrap:anywhere]">{row.pause_reason}</p>
      <form
        className="mt-3 flex min-w-0 items-center gap-2"
        onSubmit={(e) => {
          e.preventDefault();
          void resume();
        }}
      >
        <Input inputSize="sm" className="min-w-0 flex-1" placeholder="Note for its agent (optional)" value={note} onChange={(e) => setNote(e.target.value)} />
        <Button type="submit" size="xs" disabled={sending}>
          Resume
        </Button>
      </form>
      {error && <ErrorText>{error}</ErrorText>}
    </div>
  );
}
