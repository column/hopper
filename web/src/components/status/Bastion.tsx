import { useEffect, useRef, useState } from "react";
import { Input } from "@/components/ui/input";
import { Kbd } from "@/components/ui/kbd";
import { cn } from "@/lib/utils";
import { type BastionStatus, bastionAction, enterPIN, type RunStatus } from "~/api/client";
import { useLive } from "~/api/live";
import { useRunList } from "~/api/queries";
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

// BastionClock is the queue's status of the bastion, while hopper holds
// one: minutes left in its hour, how many tasks run on it, and a stop.
// BastionPrompt, beneath it, asks for the rest.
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
      // Why the bastion stopped on its own, such as its hour being up.
      return status.problem ? (
        <span className={cn(BAD, "max-w-full truncate")} title={status.problem}>
          {status.problem}
        </span>
      ) : null;
  }
}

const STATUS_BUTTON = "cursor-pointer hover:text-foreground disabled:cursor-default disabled:opacity-50";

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
          className={cn(STATUS_BUTTON, "font-medium")}
          onClick={() => {
            setConfirming(false);
            void act("stop");
          }}
        >
          Stop
        </button>
        <button type="button" className={STATUS_BUTTON} onClick={() => setConfirming(false)}>
          Cancel
        </button>
      </span>
    );
  }
  return (
    <>
      <button
        type="button"
        className={STATUS_BUTTON}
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
  // Approved steps waiting for the bastion, how many tasks they are in, and
  // the runs hopper cannot show until it has read the bastion's targets.
  steps: number;
  tasks: number;
  unresolved: number;
}

// useBastionNeed is what runs need of the bastion before they can be shown
// or run: every task's, or one task's when taskId is given; null if nothing.
export function useBastionNeed(taskId?: string): BastionNeed | null {
  const { bastion } = useLive();
  const runs = (useRunList().data ?? []).filter((r) => r.site === "bastion" && (taskId === undefined || r.task_id === taskId));
  if (!bastion || bastion.state === "up" || bastion.state === "stopping") return null;
  // A step still running when the connection dropped waits on the reconnect,
  // through its PIN and touch.
  const reconnecting = bastion.state === "lost" || bastion.state === "starting";
  const waiting = (r: RunStatus) => r.steps.filter((s) => s.state === "approved" || (reconnecting && s.state === "running")).length;
  const steps = runs.reduce((n, r) => n + waiting(r), 0);
  const unresolved = bastion.knows_targets ? 0 : runs.filter((r) => r.next > 0 && r.problem).length;
  if (steps === 0 && unresolved === 0) return null;
  const tasks = new Set(runs.filter((r) => waiting(r) > 0 || (!bastion.knows_targets && r.next > 0 && r.problem)).map((r) => r.task_id)).size;
  return { status: bastion, steps, tasks, unresolved };
}

// TaskBastion is a task's pointer to the bastion prompt, which is global: one
// start, PIN and touch serves every task's runs.
export function TaskBastion({ need }: { need: BastionNeed }) {
  const { status, steps } = need;
  const these = steps > 0 ? plural(steps, "step", "steps") : "This run";
  const ask =
    status.state === "lost" ? "reconnect it" : status.pin_prompt ? "enter your PIN" : status.state === "starting" ? "it is starting" : "start it";
  return (
    <p className="mb-3 text-note text-muted-foreground">
      {steps > 0 ? `${these} waiting on the bastion` : `${these} waits on the bastion`}: {ask} at the top left
    </p>
  );
}

// BastionPrompt is the page's one ask of the bastion, over the queue: start
// it, reconnect it, or answer its PIN or touch, for every task's runs.
export function BastionPrompt() {
  const need = useBastionNeed();
  if (!need) return null;
  return <BastionAsk need={need} />;
}

function BastionAsk({ need }: { need: BastionNeed }) {
  const { busy, error, act } = useAction();
  const { status, steps, tasks, unresolved } = need;
  const these = steps > 0 ? `${plural(steps, "step", "steps")}${tasks > 1 ? ` in ${tasks} tasks` : ""}` : unresolved === 1 ? "a run" : "runs";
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

  const box = "grid gap-2 border-b bg-amber-50 px-4 py-3 text-note dark:bg-amber-500/10";
  if (status.state === "starting") {
    if (status.pin_prompt) {
      return (
        <div className={box}>
          <p className="flex items-center gap-2">
            Enter your YubiKey PIN for the bastion ({these})
            <Kbd title="Puts the cursor in the PIN field">p</Kbd>
          </p>
          <PINField prompt={status.pin_prompt} focus={pinFocus} />
        </div>
      );
    }
    const touch = /touch|user presence/i.test(status.message ?? "");
    return (
      <div className={box}>
        {touch ? (
          <p className="font-medium">Touch your YubiKey for the bastion ({these})</p>
        ) : (
          <p className={MUTED}>
            Starting the bastion ({these})
            {status.message && <span className="ml-2 font-mono text-meta">{status.message}</span>}
          </p>
        )}
      </div>
    );
  }
  if (!offer) return null;
  const lost = status.state === "lost";
  const why = lost
    ? `Reconnect the bastion: ${these} waiting on it`
    : steps > 0
      ? `Start a bastion: ${these} waiting on it. It stops once idle, or after an hour`
      : `Start a bastion: hopper reads its accounts to show ${these}`;
  return (
    <div className={box}>
      <p>{why}</p>
      <div className="flex flex-wrap items-center gap-2">
        <Action keyLabel="b" label={lost ? "Reconnect" : "Start bastion"} primary disabled={busy} onClick={() => void act("start")} />
        {!lost && steps > 0 && <Action label="Don't start" disabled={busy} onClick={() => void act("decline")} />}
      </div>
      {!lost && steps > 0 && <p className={cn(MUTED, "text-meta")}>Don't start fails every approved step waiting on it.</p>}
      {status.problem && <p className={BAD}>{status.problem}</p>}
      {error && <p className={BAD}>{error}</p>}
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
      <span className={cn(MUTED, "text-note")}>⏎ sends it; then touch the key</span>
      {error && <span className={cn(BAD, "text-note")}>{error}</span>}
    </form>
  );
}
