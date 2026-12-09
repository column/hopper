import { useState } from "react";
import { confirmSwitch, type Link, setSwitchMode, type TailnetView } from "../api";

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
  const waiting = (view.waiting ?? []).filter((w) => !p?.runs.includes(w.run_id));
  if (!p && !view.switched && waiting.length === 0 && !view.error) return null;
  return (
    <section className="tailnet-notice" aria-live="polite">
      {p && (
        <>
          <p className="card-text">
            {p.switching ? "Switching" : p.needs_click ? "Ready to switch" : "About to switch"} to {p.to} for {runs(p.runs)}; the
            daemon and your devbox SSH drop for about {p.drop_seconds} seconds.
          </p>
          {p.needs_click && (
            <div className="tailnet-actions">
              <button type="button" disabled={busy} onClick={() => void act(() => confirmSwitch(p.to))}>
                Switch to {p.to}
              </button>
              {view.mode === "ask" && (
                <button type="button" disabled={busy} onClick={() => void act(() => setSwitchMode("auto").then(() => confirmSwitch(p.to)))}>
                  Switch, and from now on without asking
                </button>
              )}
            </div>
          )}
        </>
      )}
      {view.switched && (
        <p className="card-context">
          On {view.switched.to} for {view.batch?.length ? runs(view.batch) : "approved runs"}; hopper switches back to {view.switched.from} when
          they end.
        </p>
      )}
      {waiting.map((w) => (
        <p key={w.run_id} className="card-context">
          {w.run_id}: {w.reason}
        </p>
      ))}
      {view.error && <p className="error">Tailscale: {view.error}</p>}
      {error && <p className="error">{error}</p>}
    </section>
  );
}

export function SwitchModeToggle({ view }: { view: TailnetView | null }) {
  const [error, setError] = useState("");
  if (!view) return null;
  const next = view.mode === "ask" ? "auto" : "ask";
  return (
    <button
      type="button"
      className="mode"
      title={error || `Click to ${next === "auto" ? "switch tailnets without asking" : "ask before switching tailnets"}`}
      onClick={() => setSwitchMode(next).catch((e) => setError(String(e)))}
    >
      {view.current ?? "no tailnet"} · {view.mode === "ask" ? "asks before switching" : "switches automatically"}
    </button>
  );
}

// Connection says why the daemon is unreachable: being on another tailnet is
// not the daemon being down.
export function Connection({ pageLive, link, tailnet }: { pageLive: boolean; link: Link; tailnet: TailnetView | null }) {
  if (!pageLive) return <span className="link down">hopper up is not running</span>;
  if (link.connected) return <span className="link up">live</span>;
  if (offHome(tailnet)) {
    return <span className="link down">daemon unreachable while the laptop is on {tailnet.current}</span>;
  }
  return <span className="link down">{link.error ? `reconnecting to the daemon: ${link.error}` : "connecting to the daemon"}</span>;
}

export function offHome(t: TailnetView | null): t is TailnetView & { current: string } {
  return !!t?.current && t.current !== t.home;
}
