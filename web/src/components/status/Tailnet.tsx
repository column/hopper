import { useState } from "react";
import { confirmSwitch, type Link, type PageLink, releaseHeld, setSwitchMode, type TailnetView } from "~/api/client";
import { Action } from "~/components/requests/common";
import { BAD, BANNER, BANNER_ACTIONS, MUTED } from "./classes";

function runs(ids: string[]): string {
  return `${ids.length === 1 ? "run" : "runs"} ${ids.join(", ")}`;
}

// TailnetNotice says what a switch away from the main tailnet drops before
// hopper makes it, and why approved runs are waiting.
export function TailnetNotice({ view }: { view: TailnetView | null }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  if (!view) return null;

  const act = async (call: () => Promise<TailnetView>) => {
    setBusy(true);
    setError("");
    try {
      await call();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const p = view.pending;
  const held = view.held_runs ?? [];
  const waiting = (view.waiting ?? []).filter((w) => !p?.runs.includes(w.run_id) && !held.includes(w.run_id));
  if (!p && !view.switched && waiting.length === 0 && held.length === 0 && !view.error) return null;
  return (
    <div className={BANNER} aria-live="polite">
      {p && (
        <>
          <span>
            {p.switching ? "Switching" : "Switch"} to {p.to} for {runs(p.runs)}
            <span className={MUTED}> · daemon and SSH drop ~{p.drop_seconds}s</span>
          </span>
          {p.needs_click && (
            <span className={BANNER_ACTIONS}>
              <Action label={`Switch to ${p.to}`} primary disabled={busy} onClick={() => void act(() => confirmSwitch(p.to))} />
              {view.mode === "ask" && (
                <Action label="Always switch" disabled={busy} onClick={() => void act(() => setSwitchMode("auto").then(() => confirmSwitch(p.to)))} />
              )}
            </span>
          )}
        </>
      )}
      {view.switched && (
        <span>
          On {view.switched.to} for {view.batch?.length ? runs(view.batch) : "approved runs"}
          <span className={MUTED}> · back to {view.switched.from} after</span>
        </span>
      )}
      {held.length > 0 && (
        <>
          <span>
            {view.held} {view.held === 1 ? "read" : "reads"} with no card held for PCI
          </span>
          <span className={BANNER_ACTIONS}>
            <Action label="Release" primary disabled={busy} onClick={() => void act(releaseHeld)} />
          </span>
        </>
      )}
      {waiting.map((w) => (
        <span key={w.run_id} className={MUTED}>
          {w.run_id}: {w.reason}
        </span>
      ))}
      {view.error && <span className={BAD}>Tailscale: {view.error}</span>}
      {error && <span className={BAD}>{error}</span>}
    </div>
  );
}

export function SwitchModeToggle({ view }: { view: TailnetView | null }) {
  const [error, setError] = useState("");
  if (!view) return null;
  const next = view.mode === "ask" ? "auto" : "ask";
  return (
    <button
      type="button"
      className="cursor-pointer hover:text-foreground"
      title={error || `Click to ${next === "auto" ? "switch tailnets without asking" : "ask before switching tailnets"}`}
      onClick={() => setSwitchMode(next).catch((e) => setError(String(e)))}
    >
      {view.current ?? "no tailnet"} · {view.mode}
    </button>
  );
}

// Connection says why the daemon is unreachable: being on another tailnet is
// not the daemon being down.
export function Connection({ page, link, tailnet }: { page: PageLink; link: Link; tailnet: TailnetView | null }) {
  if (page === "down") return <span>reconnecting to hopper up</span>;
  if (page === "refused") return <span className={BAD}>this window is from an earlier hopper up; open its new link</span>;
  if (link.connected) return <span className="inline-flex items-center gap-1.5"><span className="size-1.5 rounded-full bg-seafoam-600" />live</span>;
  if (offHome(tailnet)) return <span className={BAD}>daemon unreachable on {tailnet.current}</span>;
  return (
    <span className={BAD} title={link.error}>
      {link.error ? "reconnecting" : "connecting"}
    </span>
  );
}

export function offHome(t: TailnetView | null): t is TailnetView & { current: string } {
  return !!t?.current && t.current !== t.home;
}
