import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { closeChat, closeTask, getUnpushed, type Row, type TaskDetail } from "~/api/client";
import { keys } from "~/api/queries";
import { BarRow } from "~/components/action/bar";
import { Appear } from "~/components/action/grow";
import { Action, ErrorText } from "~/components/requests/common";
import { useKeys, useModalKeys } from "~/lib/keys";
import { closeAsk, closeBlocked, closeChoices, type CloseChoice, unpushedWarning } from "./closing";

interface Props {
  row: Row;
  detail: TaskDetail | null;
  // shown puts the Close button in the bar; d works either way.
  shown: boolean;
  // yieldD leaves d to the active card, a run's Deny.
  yieldD: boolean;
  // onClosing is called as the close is sent.
  onClosing?: () => void;
  // onConfirming says whether the confirm is open, so the cards' actions
  // can step aside while it has the keyboard.
  onConfirming?: (open: boolean) => void;
}

type Step = "idle" | "asking" | "blocked";

// checkFresh is how long a worktree check made by pointing at Close answers
// the confirm.
const checkFresh = 15_000;

// Close ends the selected task or chat by hand. d asks; d or Enter closes, w
// keeps the worktree, esc backs out. A task that cannot close says why. With
// unpushed work in the worktree the confirm names it, Enter closes and
// deletes it as tape does, and d does nothing.
export function Close({ row, detail, shown, yieldD, onClosing, onConfirming }: Props) {
  const client = useQueryClient();
  const [step, setStep] = useState<Step>("idle");
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");
  // confirmed is a confirm made while the worktree check was running; it
  // closes once the check finds nothing unpushed.
  const [confirmed, setConfirmed] = useState(false);
  const chat = row.kind === "chat";
  const noun = chat || row.kind === "plan" ? row.kind : "task";
  const removes = chat || (detail?.close_removes ?? false);
  const why = closeBlocked(row, detail?.close_blocked);
  const unpushed = {
    queryKey: ["unpushed", row.id],
    queryFn: ({ signal }: { signal: AbortSignal }) => getUnpushed(row.id, signal),
    staleTime: checkFresh,
    gcTime: checkFresh,
  };
  const check = useQuery({ ...unpushed, enabled: step === "asking" && removes });
  // Pointing at Close starts the check, so the confirm usually opens with its
  // answer. The daemon checks again as it closes, so a stale answer cannot
  // lose work.
  const warm = () => {
    if (removes && !why) void client.prefetchQuery(unpushed);
  };
  const checking = removes && check.isPending;
  const warning = unpushedWarning(check.data?.unpushed ?? "");
  const atRisk = warning !== "" || check.isError;
  // While the check runs the confirm shows the safe choices it will most
  // likely offer, so its rows don't appear only once the check answers.
  const choices = closeChoices(row, detail?.close_state, removes, atRisk);

  const open = () => {
    setError("");
    setStep(why ? "blocked" : "asking");
  };
  const close = async (c: CloseChoice) => {
    setSending(true);
    setError("");
    onClosing?.();
    try {
      const opts = { keep_worktree: c.keep, discard: c.discard };
      await (chat ? closeChat(row.id, opts) : closeTask(row.id, opts));
      setStep("idle");
      void client.invalidateQueries({ queryKey: keys.view });
      void client.invalidateQueries({ queryKey: keys.task(row.id) });
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setSending(false);
    }
  };

  // pick closes as c says; a close that deletes the worktree waits for the
  // check, and goes ahead only if it finds nothing unpushed.
  const pick = (c: CloseChoice) => {
    if (checking && !c.keep) setConfirmed(true);
    else void close(c);
  };

  const confirming = step !== "idle";
  useEffect(() => {
    onConfirming?.(confirming);
    return () => onConfirming?.(false);
  }, [confirming, onConfirming]);

  useEffect(() => {
    if (!confirmed || checking) return;
    setConfirmed(false);
    if (!atRisk && choices[0]) void close(choices[0]);
  });

  useKeys((e) => {
    if (sending || step !== "idle" || e.key !== "d" || yieldD) return false;
    open();
    return true;
  });

  // While it asks, the confirm has the keyboard: no other key acts on the
  // task behind it.
  useModalKeys((e) => {
    if (sending) return false;
    if (e.key === "Escape") {
      setConfirmed(false);
      setStep("idle");
      return true;
    }
    if (step === "blocked") return e.key === "d";
    if (e.key === "Enter" || e.key === "d") {
      if (e.key === "Enter" || !atRisk) pick(choices[0]);
      return true;
    }
    const keep = choices.find((c) => c.keep);
    if (e.key === "w" && keep) {
      void close(keep);
      return true;
    }
    return false;
  }, step !== "idle");

  if (step === "blocked") {
    return (
      <Appear className="grid gap-2">
        <p className="text-note font-medium [overflow-wrap:anywhere]">Can't close {row.title}</p>
        <BarRow button={<Action keyLabel="esc" label="Back" onClick={() => setStep("idle")} />}>{why}</BarRow>
      </Appear>
    );
  }
  if (step === "asking") {
    return (
      <Appear className="grid gap-2">
        <p className="text-note font-medium [overflow-wrap:anywhere]">
          {closeAsk(row.title, atRisk)}
          {checking && <span className="ml-2 font-normal text-muted-foreground">checking for unpushed work…</span>}
        </p>
        {check.isError && <ErrorText className="mt-0">Could not check the worktree for unpushed work: {String(check.error.message)}</ErrorText>}
        {warning && <ErrorText className="mt-0">{warning}</ErrorText>}
        {choices.map((c) => (
          <BarRow key={c.key} button={<Action keyLabel={c.key} label={confirmed && !c.keep ? "Checking…" : c.label} primary={c.primary} disabled={sending || (confirmed && !c.keep)} onClick={() => pick(c)} />}>
            {c.does}
          </BarRow>
        ))}
        <BarRow button={<Action keyLabel="esc" label="Cancel" disabled={sending} onClick={() => setStep("idle")} />}>Leave the {noun} open</BarRow>
        {error && <ErrorText>{error}</ErrorText>}
      </Appear>
    );
  }
  if (!shown) return null;
  return (
    <BarRow button={<Action keyLabel="d" label={`Close ${noun}`} onClick={open} onPointerEnter={warm} onFocus={warm} />}>
      {why ? `Can't close yet: ${why}` : `End this ${noun} by hand; you confirm next`}
    </BarRow>
  );
}
