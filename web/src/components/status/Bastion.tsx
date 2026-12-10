import { useState } from "react";
import { Input } from "@/components/ui/input";
import { cn } from "@/lib/utils";
import { type BastionStatus, bastionAction, enterPIN } from "~/api/client";
import { useRunList } from "~/api/queries";
import { Action } from "~/components/requests/common";
import { useKeys } from "~/lib/keys";
import { BAD, BANNER, BANNER_ACTIONS, MUTED, WARN } from "./classes";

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

// BastionClock sits in the header while hopper holds a bastion: minutes left
// in its hour, and a way to stop it early.
export function BastionClock({ status, now }: { status: BastionStatus; now: number }) {
  const { busy, error, act } = useAction();
  switch (status.state) {
    case "up": {
      const left = minutesLeft(status, now);
      return (
        <span className={cn("tabular-nums", left !== null && left < shortOnTime && WARN)} title={error || undefined}>
          bastion {left === null ? "up" : `${left}m`}
          {status.running > 0 && ` · ${status.running} running`}
          <button type="button" className="ml-2 cursor-pointer underline underline-offset-3 hover:text-foreground" disabled={busy} onClick={() => void act("stop")}>
            stop
          </button>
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
      return null;
  }
}

interface CardProps {
  status: BastionStatus;
  now: number;
}

// BastionCard asks Ben to start the bastion when an approved step waits for
// it, or a bastion run cannot be shown until hopper has read its targets;
// and to reconnect when the connection drops. One PIN and one touch.
export function BastionCard({ status, now }: CardProps) {
  const { busy, error, act } = useAction();
  const runs = useRunList().data ?? [];
  const unresolved = status.knows_targets ? 0 : runs.filter((r) => r.site === "bastion" && r.next > 0 && r.problem).length;
  const lost = status.state === "lost";
  const offer = (status.state === "down" || lost) && (status.queued > 0 || unresolved > 0 || (lost && status.running > 0));

  useKeys((e) => {
    if (offer && !busy && e.key === "b") {
      void act("start");
      return true;
    }
    return false;
  });

  if (status.state === "starting") {
    return (
      <div className={BANNER}>
        <span>Starting the bastion</span>
        {status.pin_prompt ? <PINField prompt={status.pin_prompt} /> : <span className={MUTED}>waiting for ssh</span>}
        {status.message && <span className={cn(MUTED, "font-mono text-[12px]")}>{status.message}</span>}
      </div>
    );
  }
  if (status.state === "up") {
    const left = minutesLeft(status, now);
    if (left === null || left >= shortOnTime) return null;
    return (
      <div className={cn(BANNER, WARN)}>
        <span>Bastion stops in {plural(left, "minute", "minutes")}; running commands are cut off</span>
      </div>
    );
  }
  if (!offer) {
    const note = status.problem || status.message;
    return note ? <div className={cn(BANNER, status.problem && BAD)}>Bastion: {note}</div> : null;
  }

  const why: string[] = [];
  if (lost) why.push(status.running > 0 ? `connection dropped, ${status.running} running` : "connection dropped");
  if (status.queued > 0) why.push(`${plural(status.queued, "approved step waits", "approved steps wait")}`);
  if (unresolved > 0) why.push(`${plural(unresolved, "run needs", "runs need")} its targets`);
  return (
    <div className={BANNER}>
      <span>
        {lost ? "Reconnect the bastion" : "Start the bastion"}
        <span className={MUTED}> · {why.join(" · ")}</span>
      </span>
      {status.problem && <span className={BAD}>{status.problem}</span>}
      <span className={BANNER_ACTIONS}>
        <Action keyLabel="b" label={lost ? "Reconnect" : "Start"} primary disabled={busy} onClick={() => void act("start")} />
        {status.queued > 0 && !lost && <Action label="Fail the waiting steps" disabled={busy} onClick={() => void act("decline")} />}
      </span>
      {error && <span className={BAD}>{error}</span>}
    </div>
  );
}

// PINField hands ssh the YubiKey PIN. It is sent once and not kept.
function PINField({ prompt }: { prompt: string }) {
  const [pin, setPIN] = useState("");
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
      className="inline-flex items-center gap-2"
      onSubmit={(e) => {
        e.preventDefault();
        if (pin !== "") void send(pin);
      }}
    >
      <label htmlFor="bastion-pin">{prompt}</label>
      <Input
        id="bastion-pin"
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
      <span className={MUTED}>then touch the key</span>
      {error && <span className={BAD}>{error}</span>}
    </form>
  );
}
