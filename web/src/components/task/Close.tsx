import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { closeChat, closeTask, getUnpushed, type Row, type TaskDetail } from "~/api/client";
import { keys } from "~/api/queries";
import { BarRow } from "~/components/action/bar";
import { Action, ErrorText } from "~/components/requests/common";
import { useKeys } from "~/lib/keys";
import { closeAsk, closeBlocked, closeDoes, unpushedWarning } from "./closing";

interface Props {
  row: Row;
  detail: TaskDetail | null;
  // shown puts the Close button in the bar; d works either way.
  shown: boolean;
  // yieldD leaves d to the active card, a run's Deny.
  yieldD: boolean;
}

type Step = "idle" | "asking" | "blocked";

// Close ends the selected task or chat by hand. d asks; d or Enter closes, w
// keeps a task's worktree, esc backs out. A task that cannot close says why,
// and a worktree with unpushed work can only be kept.
export function Close({ row, detail, shown, yieldD }: Props) {
  const client = useQueryClient();
  const [step, setStep] = useState<Step>("idle");
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");
  // confirmed is a confirm made while the worktree check was running; it
  // closes once the check finds nothing unpushed.
  const [confirmed, setConfirmed] = useState(false);
  const chat = row.kind === "chat";
  const noun = chat ? "chat" : "task";
  const removes = !chat && (detail?.close_removes ?? false);
  const why = closeBlocked(row, detail?.close_blocked);
  const check = useQuery({
    queryKey: ["unpushed", row.id],
    queryFn: ({ signal }) => getUnpushed(row.id, signal),
    enabled: step === "asking" && removes,
    staleTime: 0,
    gcTime: 0,
  });
  const checking = removes && check.isPending;
  const warning = unpushedWarning(check.data?.unpushed ?? "");
  const canClose = !removes || (!checking && !check.isError && warning === "");

  const open = () => {
    setError("");
    setStep(why ? "blocked" : "asking");
  };
  const close = async (keep: boolean) => {
    setSending(true);
    setError("");
    try {
      await (chat ? closeChat(row.id) : closeTask(row.id, { keep_worktree: keep }));
      setStep("idle");
      void client.invalidateQueries({ queryKey: keys.view });
      void client.invalidateQueries({ queryKey: keys.task(row.id) });
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setSending(false);
    }
  };

  useEffect(() => {
    if (!confirmed || checking) return;
    setConfirmed(false);
    if (canClose) void close(false);
  });

  useKeys((e) => {
    if (sending) return false;
    if (step === "idle") {
      if (e.key !== "d" || yieldD) return false;
      open();
      return true;
    }
    if (e.key === "Escape") {
      setConfirmed(false);
      setStep("idle");
      return true;
    }
    if (step === "blocked") return e.key === "d";
    if (e.key === "Enter" || e.key === "d") {
      if (checking) setConfirmed(true);
      else if (canClose) void close(false);
      return true;
    }
    if (e.key === "w" && removes) {
      void close(true);
      return true;
    }
    return false;
  }, step !== "idle");

  if (step === "blocked") {
    return (
      <div className="grid gap-2">
        <p className="text-[13px] font-medium [overflow-wrap:anywhere]">Can't close {row.title}</p>
        <BarRow button={<Action keyLabel="esc" label="Back" onClick={() => setStep("idle")} />}>{why}</BarRow>
      </div>
    );
  }
  if (step === "asking") {
    return (
      <div className="grid gap-2">
        <p className="text-[13px] font-medium [overflow-wrap:anywhere]">{closeAsk(row.title, warning !== "" || check.isError)}</p>
        {checking && <p className="text-[13px] text-muted-foreground">Checking the worktree for unpushed work…</p>}
        {check.isError && <ErrorText className="mt-0">Could not check the worktree for unpushed work: {String(check.error.message)}</ErrorText>}
        {warning && <ErrorText className="mt-0">{warning}</ErrorText>}
        {canClose && (
          <BarRow button={<Action keyLabel="⏎" label={chat ? "Close chat" : "Close task"} primary disabled={sending} onClick={() => void close(false)} />}>
            {chat ? "Stop its session and remove its worktree" : closeDoes(row.ticket, detail?.close_state, removes)}
          </BarRow>
        )}
        {removes && (
          <BarRow button={<Action keyLabel="w" label="Keep worktree" primary={warning !== ""} disabled={sending} onClick={() => void close(true)} />}>
            {closeDoes(row.ticket, detail?.close_state, false)}; the worktree and branch stay
          </BarRow>
        )}
        <BarRow button={<Action keyLabel="esc" label="Cancel" disabled={sending} onClick={() => setStep("idle")} />}>Leave the {noun} open</BarRow>
        {error && <ErrorText>{error}</ErrorText>}
      </div>
    );
  }
  if (!shown) return null;
  return (
    <BarRow button={<Action keyLabel="d" label={chat ? "Close chat" : "Close task"} onClick={open} />}>
      {why ? `Can't close yet: ${why}` : `End this ${noun} by hand; you confirm next`}
    </BarRow>
  );
}
