import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { type Row, skipReview } from "~/api/client";
import { keys } from "~/api/queries";
import { BarRow } from "~/components/action/bar";
import { Action, ErrorText } from "~/components/requests/common";
import { useKeys } from "~/lib/keys";
import { skipLabel } from "./loop";

// SkipReview sends the task's work to Ben without the agent review, or ends
// the one in progress.
export function SkipReview({ row }: { row: Row }) {
  const client = useQueryClient();
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");

  const skip = async () => {
    setSending(true);
    setError("");
    try {
      await skipReview(row.id);
      void client.invalidateQueries({ queryKey: keys.view });
      void client.invalidateQueries({ queryKey: keys.task(row.id) });
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setSending(false);
    }
  };

  useKeys((e) => {
    if (e.key !== "s" || sending) return false;
    void skip();
    return true;
  });

  return (
    <>
      <BarRow button={<Action keyLabel="s" label="Skip agent review" disabled={sending} onClick={() => void skip()} />}>{skipLabel(row.loop)}</BarRow>
      {error && <ErrorText>{error}</ErrorText>}
    </>
  );
}
