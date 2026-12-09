import { useState } from "react";
import { type BastionStatus, bastionAction, enterPIN, type RunSummary } from "./api";
import { useKeys } from "./keys";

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
        <span className={`bastion-clock${left !== null && left < shortOnTime ? " short" : ""}`} title={error || undefined}>
          bastion {left === null ? "up" : `${left}m left`}
          {status.running > 0 && ` · ${status.running} running`}
          <button type="button" className="link-button" disabled={busy} onClick={() => void act("stop")}>
            stop
          </button>
        </span>
      );
    }
    case "starting":
      return <span className="bastion-clock">bastion starting</span>;
    case "lost":
      return <span className="bastion-clock short">bastion disconnected</span>;
    case "stopping":
      return <span className="bastion-clock">bastion stopping</span>;
    default:
      return null;
  }
}

interface CardProps {
  status: BastionStatus;
  runs: RunSummary[];
  now: number;
}

// BastionCard asks Ben to start the bastion when an approved step waits for
// it, or a bastion run cannot be shown until hopper has read its targets;
// and to reconnect when the connection drops. One PIN and one touch.
export function BastionCard({ status, runs, now }: CardProps) {
  const { busy, error, act } = useAction();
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
      <section className="card active bastion">
        <p className="card-text">Starting the bastion</p>
        {status.pin_prompt ? (
          <PINField prompt={status.pin_prompt} />
        ) : (
          <p className="card-context">hopper asks for your YubiKey PIN here once ssh reaches the bastion. Then touch the key when it blinks.</p>
        )}
        {status.message && <p className="bastion-said">{status.message}</p>}
      </section>
    );
  }
  if (status.state === "up") {
    const left = minutesLeft(status, now);
    if (left === null || left >= shortOnTime) return null;
    return (
      <section className="card active bastion">
        <p className="card-text warn">The bastion stops for good in {plural(left, "minute", "minutes")}.</p>
        <p className="card-context">A command still running then is cut off. A step approved after that starts a new bastion, with another PIN and touch.</p>
      </section>
    );
  }
  if (!offer) {
    const note = status.problem || status.message;
    return note ? <p className={status.problem ? "error" : "hint"}>bastion: {note}</p> : null;
  }

  const why: string[] = [];
  if (lost) {
    why.push(
      status.running > 0
        ? `The connection dropped. ${plural(status.running, "command keeps", "commands keep")} running on the bastion; reconnecting picks up the output where it stopped.`
        : "The connection dropped.",
    );
  }
  if (status.queued > 0) why.push(`${plural(status.queued, "approved step waits", "approved steps wait")} for it.`);
  if (unresolved > 0) {
    why.push(
      `${plural(unresolved, "bastion run waits", "bastion runs wait")} for your decision. hopper shows where each step lands once it has read the bastion's accounts and contexts.`,
    );
  }
  why.push("One PIN and one touch. hopper stops it after 10 minutes with nothing to run.");
  return (
    <section className="card active bastion">
      <p className="card-text">{lost ? "Reconnect the bastion" : "Start the bastion"}</p>
      {why.map((line) => (
        <p key={line} className="card-context">
          {line}
        </p>
      ))}
      {status.problem && <p className="error">{status.problem}</p>}
      <div className="actions">
        <button type="button" disabled={busy} onClick={() => void act("start")}>
          <kbd>b</kbd> {lost ? "Reconnect" : "Start"}
        </button>
        {status.queued > 0 && !lost && (
          <button type="button" className="quiet" disabled={busy} onClick={() => void act("decline")}>
            Not now: fail the waiting steps
          </button>
        )}
      </div>
      {error && <p className="error">{error}</p>}
    </section>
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
      className="pin"
      onSubmit={(e) => {
        e.preventDefault();
        if (pin !== "") void send(pin);
      }}
    >
      <label className="card-context" htmlFor="bastion-pin">
        {prompt}
      </label>
      <input
        id="bastion-pin"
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
      <p className="hint">enter send · esc cancel · then touch the key when it blinks</p>
      {error && <p className="error">{error}</p>}
    </form>
  );
}
