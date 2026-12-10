import { useEffect, useRef, useState } from "react";
import { Input } from "@/components/ui/input";
import { Kbd } from "@/components/ui/kbd";
import { cn } from "@/lib/utils";
import { type BastionStatus, bastionAction, enterPIN, type RunStatus } from "~/api/client";
import { useLive } from "~/api/live";
import { useRunList } from "~/api/queries";
import { BarRow } from "~/components/action/bar";
import { Action } from "~/components/requests/common";
import { useKeys } from "~/lib/keys";
import { BAD, MUTED, WARN } from "./classes";

const shortOnTime = 5;

function minutesLeft(b: BastionStatus, now: number): number | null {
  if (!b.expires_at) return null;
  return Math.max(0, Math.floor((Date.parse(b.expires_at) - now) / 60_000));
}

function plural(n: number, one: string, many: string): string {
  return `${n} ${n === 1 ? one : many}`;
}

function useAction() {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const act = async (action: "start" | "stop" | "decline") => {
    setBusy(true);
    setError("");
    try {
      await bastionAction(action);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };
  return { busy, error, act };
}

// tasksRunning counts the tasks with a step running on the bastion.
function tasksRunning(runs: RunStatus[]): number {
  return new Set(runs.filter((r) => r.site === "bastion" && r.steps.some((s) => s.state === "running")).map((r) => r.task_id)).size;
}

// BastionClock is the header's status of the bastion, while hopper holds
// one: minutes left in its hour, how many tasks run on it, and a stop. Each
// task asks for the rest in its own bar.
export function BastionClock({ status, now }: { status: BastionStatus; now: number }) {
  const runs = useRunList().data ?? [];
  switch (status.state) {
    case "up": {
      const left = minutesLeft(status, now);
      const running = tasksRunning(runs);
      return (
        <span className="inline-flex items-center gap-3">
          <span className={cn("tabular-nums", left !== null && left < shortOnTime && WARN)}>
            bastion up{left !== null && ` · ${left}m left`}
            {running > 0 && ` · ${plural(running, "task", "tasks")} running`}
          </span>
          <StopBastion running={status.running} />
        </span>
      );
    }
    case "starting":
      return <span>bastion starting</span>;
    case "lost":
      return <span className={WARN}>bastion disconnected</span>;
    case "stopping":
      return <span>bastion stopping</span>;
    default:
      return status.problem ? <span className={BAD} title={status.problem}>bastion failed</span> : null;
  }
}

const HEADER_BUTTON = "cursor-pointer hover:text-foreground disabled:cursor-default disabled:opacity-50";

// StopBastion stops the bastion now. A running step is cut off, so Ben
// confirms that first.
function StopBastion({ running }: { running: number }) {
  const { busy, error, act } = useAction();
  const [confirming, setConfirming] = useState(false);
  if (confirming) {
    return (
      <span className={cn("inline-flex items-center gap-2", WARN)}>
        a step is running; stopping cuts it off
        <button
          type="button"
          className={cn(HEADER_BUTTON, "font-medium")}
          onClick={() => {
            setConfirming(false);
            void act("stop");
          }}
        >
          Stop
        </button>
        <button type="button" className={HEADER_BUTTON} onClick={() => setConfirming(false)}>
          Cancel
        </button>
      </span>
    );
  }
  return (
    <>
      <button
        type="button"
        className={HEADER_BUTTON}
        disabled={busy}
        onClick={() => (running > 0 ? setConfirming(true) : void act("stop"))}
      >
        Stop bastion
      </button>
      {error && <span className={BAD} title={error}>couldn't stop it</span>}
    </>
  );
}

export interface BastionNeed {
  status: BastionStatus;
  // Approved steps of the task's runs waiting for the bastion, the same in
  // other tasks, and the task's runs hopper cannot show until it has read
  // the bastion's targets.
  steps: number;
  elsewhere: number;
  unresolved: number;
}

// useBastionNeed is what the task needs of the bastion before its runs can
// be shown or run, or null if nothing.
export function useBastionNeed(taskId: string): BastionNeed | null {
  const { bastion } = useLive();
  const all = (useRunList().data ?? []).filter((r) => r.site === "bastion");
  if (!bastion || bastion.state === "up" || bastion.state === "stopping") return null;
  // A step still running when the connection dropped waits on the reconnect,
  // through its PIN and touch.
  const reconnecting = bastion.state === "lost" || bastion.state === "starting";
  const waiting = (runs: RunStatus[]) =>
    runs.reduce((n, r) => n + r.steps.filter((s) => s.state === "approved" || (reconnecting && s.state === "running")).length, 0);
  const runs = all.filter((r) => r.task_id === taskId);
  const steps = waiting(runs);
  const unresolved = bastion.knows_targets ? 0 : runs.filter((r) => r.next > 0 && r.problem).length;
  if (steps === 0 && unresolved === 0) return null;
  return { status: bastion, steps, elsewhere: waiting(all) - steps, unresolved };
}

// TaskBastion is the task's ask of the bastion, in its bar: start it,
// reconnect it, or answer its PIN or touch.
export function TaskBastion({ need }: { need: BastionNeed }) {
  const { busy, error, act } = useAction();
  const { status, steps, elsewhere, unresolved } = need;
  const these = steps > 0 ? `these ${plural(steps, "step", "steps")}` : "this run";
  const offer = status.state === "down" || status.state === "lost";
  const [pinFocus, setPinFocus] = useState(0);

  useKeys((e) => {
    if (offer && !busy && e.key === "b") {
      void act("start");
      return true;
    }
    if (status.pin_prompt && e.key === "p") {
      setPinFocus((n) => n + 1);
      return true;
    }
    return false;
  });

  if (status.state === "starting") {
    if (status.pin_prompt) {
      return (
        <div className="mb-3 grid gap-2">
          <p className="flex items-center gap-2 text-[13px]">
            Enter your YubiKey PIN: the bastion for {these} is waiting on it
            <Kbd title="Puts the cursor in the PIN field">p</Kbd>
          </p>
          <PINField prompt={status.pin_prompt} focus={pinFocus} />
        </div>
      );
    }
    const touch = /touch|user presence/i.test(status.message ?? "");
    return (
      <p className="mb-3 text-[13px]">
        {touch ? `Touch your YubiKey: the bastion for ${these} is waiting on it` : <span className={MUTED}>Starting the bastion for {these}</span>}
        {!touch && status.message && <span className={cn(MUTED, "ml-2 font-mono text-[12px]")}>{status.message}</span>}
      </p>
    );
  }
  if (!offer) return null;
  const lost = status.state === "lost";
  const why = lost
    ? `Reconnect the bastion: ${these} ${steps === 1 ? "is" : "are"} waiting on it`
    : steps > 0
      ? `Start a bastion: needed to run ${these}; it stops on its own once idle, or after an hour`
      : `Start a bastion: hopper reads its accounts and clusters to show ${unresolved === 1 ? "this run" : "these runs"}`;
  return (
    <div className="mb-3 grid gap-2">
      <BarRow button={<Action keyLabel="b" label={lost ? "Reconnect" : "Start bastion"} primary disabled={busy} onClick={() => void act("start")} />}>
        <span className="text-foreground">{why}</span>
      </BarRow>
      {!lost && steps > 0 && (
        <BarRow button={<Action label="Don't start" disabled={busy} onClick={() => void act("decline")} />}>
          {elsewhere > 0
            ? `Fail every approved step waiting on it: these, and ${plural(elsewhere, "step", "steps")} of other tasks`
            : "Fail the approved steps waiting on it"}
        </BarRow>
      )}
      {status.problem && <p className={cn("text-[13px]", BAD)}>{status.problem}</p>}
      {error && <p className={cn("text-[13px]", BAD)}>{error}</p>}
    </div>
  );
}

// PINField hands ssh the YubiKey PIN. It is sent once and not kept.
function PINField({ prompt, focus }: { prompt: string; focus: number }) {
  const [pin, setPIN] = useState("");
  const input = useRef<HTMLInputElement>(null);
  useEffect(() => input.current?.focus(), [focus]);
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");
  const send = async (value: string) => {
    setSending(true);
    setError("");
    try {
      await enterPIN(value);
      setPIN("");
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setSending(false);
    }
  };
  return (
    <form
      className="flex items-center gap-2"
      onSubmit={(e) => {
        e.preventDefault();
        if (pin !== "") void send(pin);
      }}
    >
      <Input
        ref={input}
        id="bastion-pin"
        aria-label={prompt}
        title={prompt}
        placeholder="YubiKey PIN"
        inputSize="sm"
        className="w-48"
        type="password"
        autoComplete="off"
        autoFocus
        disabled={sending}
        value={pin}
        onChange={(e) => setPIN(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Escape") void send("");
        }}
      />
      <span className={cn(MUTED, "text-[13px]")}>⏎ sends it; then touch the key</span>
      {error && <span className={cn(BAD, "text-[13px]")}>{error}</span>}
    </form>
  );
}
