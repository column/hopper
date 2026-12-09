import { useEffect, useState } from "react";
import { getTaskRuns, type RunStatus } from "../api";
import { type OutputTarget, RunText, Step } from "../requests/Run";
import { age } from "../time";

interface Props {
  taskId: string;
  // Runs still shown as a request card are left out here.
  openIds: string[];
  runsTick: number;
  now: number;
  onOpen: (target: OutputTarget) => void;
  // Called when a step of a run listed here starts, so its output can follow.
  onExecuting: (target: OutputTarget) => void;
}

// Runs lists the task's past runs from this laptop's records, newest first.
export function Runs({ taskId, openIds, runsTick, now, onOpen, onExecuting }: Props) {
  const [runs, setRuns] = useState<RunStatus[]>([]);
  const [error, setError] = useState("");

  useEffect(() => {
    let current = true;
    getTaskRuns(taskId)
      .then((r) => {
        if (!current) return;
        setRuns(r);
        setError("");
      })
      .catch((e) => current && setError(e instanceof Error ? e.message : String(e)));
    return () => {
      current = false;
    };
  }, [taskId, runsTick]);

  const past = runs.filter((r) => !openIds.includes(r.id));
  const executing = firstExecuting(past);
  useEffect(() => {
    if (executing) onExecuting(executing);
  }, [executing?.runId, executing?.step]);
  if (past.length === 0 && !error) return null;
  return (
    <section className="past-runs">
      <h3>Runs</h3>
      {error && <p className="error">{error}</p>}
      {past.map((r) => (
        <details key={r.id} className="past-run">
          <summary>
            <span className={`past-result ${result(r).tone}`}>{result(r).text}</span>
            <span className="past-reason">{r.reason}</span>
            {r.decided_at && <span className="past-age">{age(r.decided_at, now)}</span>}
          </summary>
          <RunText status={r} />
          <ol className="steps">
            {r.steps.map((s) => (
              <Step key={s.step} step={s} onOpen={() => onOpen({ runId: r.id, step: s.step })} />
            ))}
          </ol>
        </details>
      ))}
    </section>
  );
}

// A run approved in full stops being a request once every step is decided,
// so its later steps start from here.
function firstExecuting(runs: RunStatus[]): OutputTarget | null {
  for (const r of runs) {
    const s = r.steps.find((s) => s.state === "running" || s.state === "approved");
    if (s) return { runId: r.id, step: s.step };
  }
  return null;
}

function result(r: RunStatus): { text: string; tone: string } {
  const stopped = r.steps.find((s) => s.state !== "succeeded");
  if (!stopped) return { text: "succeeded", tone: "ok" };
  switch (stopped.state) {
    case "running":
    case "approved":
      return { text: `running step ${stopped.step}`, tone: "busy" };
    case "awaiting approval":
      return { text: `paused at step ${stopped.step}`, tone: "busy" };
    case "denied":
      return { text: `denied at step ${stopped.step}`, tone: "bad" };
    default:
      return { text: `${stopped.state} at step ${stopped.step}`, tone: "bad" };
  }
}
