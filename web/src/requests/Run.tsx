import { useEffect, useState } from "react";
import { ApiError, approveRun, denyRun, getRun, type Request, type Resolved, type RunStatus, type StepState, type StepStatus } from "../api";
import { useKeys } from "../keys";
import { segments, unusual } from "../text";
import { Status, TextBox } from "./common";

// The agent's reason for a run is at most this long; a denial's reason too.
const denyReasonLimit = 300;

export interface OutputTarget {
  runId: string;
  step: number;
}

interface Props {
  request: Request;
  active: boolean;
  // Bumped whenever a run on this laptop changes.
  runsTick: number;
  onExecuting: (target: OutputTarget) => void;
  onOpen: (target: OutputTarget) => void;
}

type Armed = "all" | "step" | null;

export function Run({ request, active, runsTick, onExecuting, onOpen }: Props) {
  const [status, setStatus] = useState<RunStatus | null>(null);
  const [loadError, setLoadError] = useState("");
  const [armed, setArmed] = useState<Armed>(null);
  const [denying, setDenying] = useState(false);
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    let current = true;
    getRun(request.id)
      .then((st) => {
        if (!current) return;
        setStatus(st);
        setLoadError("");
      })
      .catch((e) => current && setLoadError(e instanceof ApiError ? e.message : String(e)));
    return () => {
      current = false;
    };
  }, [request.id, runsTick]);

  // Enter approves what is on screen; if that changes, arm again.
  useEffect(() => setArmed(null), [status?.digest, status?.next]);

  const executing = status?.steps.find((s) => s.state === "running" || s.state === "approved");
  useEffect(() => {
    if (executing) onExecuting({ runId: request.id, step: executing.step });
  }, [request.id, executing?.step]);

  // A refused decision shows the run as it is now, so a run that changed
  // since it was shown must be read and confirmed again.
  const decide = async (call: () => Promise<RunStatus>) => {
    setSending(true);
    setError("");
    try {
      setStatus(await call());
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      try {
        setStatus(await getRun(request.id));
      } catch {
        // The error above already says what went wrong.
      }
    } finally {
      setSending(false);
      setArmed(null);
    }
  };

  const waiting = status !== null && status.next > 0 && !sending && !denying;
  const remaining = status ? status.steps.length - status.next + 1 : 0;

  useKeys((e) => {
    if (!active || !waiting || !status) return false;
    if (armed) {
      if (e.key === "Enter") {
        const digest = status.digest ?? "";
        void decide(() => approveRun(status.id, digest, armed === "step"));
        return true;
      }
      if (e.key === "Escape") {
        setArmed(null);
        return true;
      }
    }
    if (e.key === "d") {
      setArmed(null);
      setDenying(true);
      return true;
    }
    if (status.problem) return false;
    if (e.key === "a") {
      setArmed(remaining > 1 ? "all" : "step");
      return true;
    }
    if (e.key === "s") {
      setArmed("step");
      return true;
    }
    return false;
  }, true);

  if (!status) return loadError ? <p className="error">{loadError}</p> : <p className="empty">Reading the run…</p>;

  return (
    <div className="run">
      <p className="run-head">
        Run on <strong>{status.site}</strong> · {status.steps.length} step{status.steps.length === 1 ? "" : "s"}
        {status.tailnet && <> · needs {status.tailnet}</>}
        {status.digest && <span className="digest"> · digest {status.digest.slice(0, 12)}</span>}
      </p>
      <RunText status={status} />
      {status.problem && <p className="error">It cannot be approved: {status.problem}</p>}
      {status.warning && <p className="warning">{status.warning}</p>}
      {status.waiting && <p className="warning">{status.waiting}</p>}
      <ol className="steps">
        {status.steps.map((s) => (
          <Step key={s.step} step={s} next={s.step === status.next} onOpen={() => onOpen({ runId: status.id, step: s.step })} />
        ))}
      </ol>
      {denying && !sending ? (
        <TextBox
          label={`Why step ${status.next} should not run, for the agent`}
          limit={denyReasonLimit}
          onCancel={() => setDenying(false)}
          onSend={(text) => {
            setDenying(false);
            void decide(() => denyRun(status.id, text));
          }}
        />
      ) : (
        active && waiting && <RunHint armed={armed} next={status.next} remaining={remaining} problem={!!status.problem} />
      )}
      <Status sending={sending} error={error} />
    </div>
  );
}

function RunHint({ armed, next, remaining, problem }: { armed: Armed; next: number; remaining: number; problem: boolean }) {
  if (armed === "all") return <p className="hint armed">enter runs all {remaining} steps · esc cancel</p>;
  if (armed === "step") return <p className="hint armed">enter runs step {next} · esc cancel</p>;
  if (problem) return <p className="hint">d deny</p>;
  if (remaining === 1) return <p className="hint">a approve · d deny</p>;
  return <p className="hint">a approve all · s step through · d deny</p>;
}

// RunText is the agent's account of the run: plain text, never markup.
export function RunText({ status }: { status: RunStatus }) {
  return (
    <>
      <p className="card-text">{status.reason}</p>
      {status.evidence && (
        <p className="card-context">
          <span className="label">Evidence</span> {status.evidence}
        </p>
      )}
      {status.expected && (
        <p className="card-context">
          <span className="label">Expected</span> {status.expected}
        </p>
      )}
    </>
  );
}

const stateLabels: Record<StepState, string> = {
  "awaiting approval": "awaiting approval",
  approved: "approved, waiting to start",
  running: "running",
  succeeded: "succeeded",
  failed: "failed",
  denied: "denied",
  skipped: "skipped",
  unknown: "interrupted, outcome unknown",
};

export function Step({ step, next = false, onOpen }: { step: StepStatus; next?: boolean; onOpen?: () => void }) {
  const marked = unusual([...(step.argv ?? []), ...Object.values(step.resolved ?? {})]);
  return (
    <li className={`step step-${step.state.replace(" ", "-")}${next ? " next" : ""}`}>
      <div className="step-head">
        <span className="step-n">{step.step}</span>
        <span className="step-tool">{step.tool}</span>
        {step.action && <strong className="step-verb">{step.action}</strong>}
        <span className="step-state">{stateLabels[step.state] ?? step.state}</span>
      </div>
      {step.resolved && <Target tool={step.tool} resolved={step.resolved} />}
      {step.argv && <Argv argv={step.argv} action={step.action} />}
      {marked.length > 0 && <p className="unusual">Not plain ASCII: {marked.join(", ")}</p>}
      {step.capture &&
        Object.entries(step.capture).map(([name, path]) => (
          <p key={name} className="step-capture">
            captures <code>{`{{${name}}}`}</code> from <code>{path}</code>
          </p>
        ))}
      <Outcome step={step} onOpen={onOpen} />
    </li>
  );
}

function Outcome({ step, onOpen }: { step: StepStatus; onOpen?: () => void }) {
  const ended = step.state !== "awaiting approval" && step.state !== "approved" && step.state !== "running";
  if (!ended && !onOpen) return null;
  const parts: string[] = [];
  if (step.exit_code !== undefined) parts.push(`exit ${step.exit_code}`);
  if (step.started_at && step.ended_at) parts.push(duration(Date.parse(step.ended_at) - Date.parse(step.started_at)));
  return (
    <>
      {parts.length > 0 && <p className="step-result">{parts.join(" · ")}</p>}
      {ended && step.summary && <pre className="step-summary">{step.summary}</pre>}
      {onOpen && step.output_dir && (
        <button type="button" className="open-output" onClick={onOpen}>
          open output
        </button>
      )}
    </>
  );
}

export function duration(ms: number): string {
  if (!Number.isFinite(ms) || ms < 0) return "";
  if (ms < 10_000) return `${(ms / 1000).toFixed(1)}s`;
  const seconds = Math.round(ms / 1000);
  if (seconds < 60) return `${seconds}s`;
  return `${Math.floor(seconds / 60)}m ${seconds % 60}s`;
}

function Target({ tool, resolved: r }: { tool: string; resolved: Resolved }) {
  const fields: [string, string | undefined][] =
    tool === "aws"
      ? [
          ["account", r.account_name],
          ["id", r.account_id],
          ["role", r.role],
          ["region", r.region],
        ]
      : [
          ["cluster", r.cluster],
          ["namespace", r.namespace],
          ["context", r.context],
          ["server", r.server],
        ];
  return (
    <dl className="target">
      {fields
        .filter(([, v]) => v)
        .map(([label, v]) => (
          <div key={label}>
            <dt>{label}</dt>
            <dd>
              <Marked text={v!} />
            </dd>
          </div>
        ))}
    </dl>
  );
}

// Argv shows each argument in its own box, so where one ends is never in
// doubt, and picks out the words that name the action.
function Argv({ argv, action }: { argv: string[]; action?: string }) {
  const words = (action ?? "").split(" ").filter(Boolean);
  let w = 0;
  return (
    <p className="argv">
      {argv.map((arg, i) => {
        const verb = i > 0 && w < words.length && arg === words[w];
        if (verb) w++;
        return (
          <span key={i} className={verb ? "arg verb" : "arg"}>
            {arg === "" ? <span className="empty-arg">empty</span> : <Marked text={arg} />}
          </span>
        );
      })}
    </p>
  );
}

function Marked({ text }: { text: string }) {
  return (
    <>
      {segments(text).map((s, i) =>
        s.codePoint ? (
          <mark key={i} className="unusual-char" title={s.codePoint}>
            {s.invisible ? s.codePoint : s.text}
          </mark>
        ) : (
          s.text
        ),
      )}
    </>
  );
}
