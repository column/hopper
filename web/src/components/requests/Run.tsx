import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { cn } from "@/lib/utils";
import { approveRun, denyRun, type Request, type Resolved, type RunStatus, type StepState, type StepStatus } from "~/api/client";
import { keys, useRun } from "~/api/queries";
import { useKeys } from "~/lib/keys";
import { commandLine } from "~/lib/shell";
import { segments, unusual } from "~/lib/text";
import { BarRow, InBar } from "~/components/action/bar";
import { Action, BarActions, CardText, ErrorText, Fields, Status, TextBox } from "./common";

// The agent's reason for a run is at most this long; a denial's reason too.
const denyReasonLimit = 300;

export interface OutputTarget {
  runId: string;
  step: number;
}

interface Props {
  request: Request;
  active: boolean;
  onExecuting: (target: OutputTarget) => void;
  onOpen: (target: OutputTarget) => void;
  // Called once a decision leaves nothing to approve.
  onDecided?: () => void;
}

type Armed = "all" | "step" | null;

export function Run({ request, active, onExecuting, onOpen, onDecided }: Props) {
  const client = useQueryClient();
  const run = useRun(request.id);
  const status = run.data ?? null;
  const [armed, setArmed] = useState<Armed>(null);
  const [denying, setDenying] = useState(false);
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");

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
      const decided = await call();
      client.setQueryData(keys.run(request.id), decided);
      if (decided.steps.every((s) => s.state !== "awaiting approval")) onDecided?.();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      void client.invalidateQueries({ queryKey: keys.run(request.id) });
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

  if (!status) return run.error ? <ErrorText className="mt-0">{run.error.message}</ErrorText> : null;

  const approve = (mode: Armed) => {
    if (armed !== mode) return setArmed(mode);
    void decide(() => approveRun(status.id, status.digest ?? "", mode === "step"));
  };

  return (
    <div>
      <p className="mb-1 text-[12px] text-muted-foreground">
        {status.site} · {status.steps.length} step{status.steps.length === 1 ? "" : "s"}
        {status.tailnet && <> · {status.tailnet}</>}
        {status.digest && <> · <span className="font-mono">{status.digest.slice(0, 12)}</span></>}
      </p>
      <RunText status={status} />
      {status.warning && <Warning>{status.warning}</Warning>}
      {status.waiting && <Warning>{status.waiting}</Warning>}
      <ol className="mt-3 grid gap-2">
        {status.steps.map((s) => (
          <Step key={s.step} step={s} next={s.step === status.next} onOpen={() => onOpen({ runId: status.id, step: s.step })} />
        ))}
      </ol>
      {active && (
        <InBar>
          {denying && !sending ? (
            <TextBox
              label={`Why not step ${status.next}? Your reason goes to the agent`}
              limit={denyReasonLimit}
              onCancel={() => setDenying(false)}
              onSend={(text) => {
                setDenying(false);
                void decide(() => denyRun(status.id, text));
              }}
            />
          ) : waiting ? (
            <RunActions
              status={status}
              armed={armed}
              remaining={remaining}
              onApprove={approve}
              onCancel={() => setArmed(null)}
              onDeny={() => setDenying(true)}
            />
          ) : (
            !sending && <p className="text-[13px] text-muted-foreground">{progress(status)}</p>
          )}
          <Status sending={sending} error={error} />
        </InBar>
      )}
    </div>
  );
}

function Warning({ children }: { children: React.ReactNode }) {
  return <p className="mt-2 text-[13px] whitespace-pre-wrap text-yellow-700 dark:text-yellow-500">{children}</p>;
}

interface ActionsProps {
  status: RunStatus;
  armed: Armed;
  remaining: number;
  onApprove: (mode: Armed) => void;
  onCancel: () => void;
  onDeny: () => void;
}

// RunActions approves in two presses, a or s and then enter, so the second
// press confirms the run as shown. Each says what will run, and where.
function RunActions({ status, armed, remaining, onApprove, onCancel, onDeny }: ActionsProps) {
  const next = status.next;
  const left = status.steps.filter((s) => s.step >= next);
  const all = remaining > 1 ? `steps ${next}–${status.steps.length}` : `step ${next}`;
  if (armed) {
    const what = armed === "all" ? all : `step ${next}`;
    return (
      <BarActions>
        <BarRow button={<Action keyLabel="⏎" label={armed === "all" ? `Run ${remaining} steps` : `Run step ${next}`} primary onClick={() => onApprove(armed)} />}>
          Confirm: run {what} exactly as shown, {where(status.site)}
        </BarRow>
        <BarRow button={<Action keyLabel="esc" label="Cancel" onClick={onCancel} />}>Back; nothing runs</BarRow>
      </BarActions>
    );
  }
  return (
    <BarActions>
      {status.problem && <ErrorText className="mt-0">Can't approve: {status.problem}</ErrorText>}
      {!status.problem && (
        <BarRow button={<Action keyLabel="a" label={remaining > 1 ? "Approve all" : "Approve"} primary onClick={() => onApprove(remaining > 1 ? "all" : "step")} />}>
          Run {all} {where(status.site)}: {scope(left)}
        </BarRow>
      )}
      {!status.problem && remaining > 1 && (
        <BarRow button={<Action keyLabel="s" label="Step through" onClick={() => onApprove("step")} />}>
          Run step {next} only: {scope(left.slice(0, 1))}; then decide on step {next + 1}
        </BarRow>
      )}
      <BarRow button={<Action keyLabel="d" label="Deny" onClick={onDeny} />}>
        Run nothing{remaining > 1 ? ` from step ${next} on` : ""}; write why, and the agent gets your reason
      </BarRow>
    </BarActions>
  );
}

function where(site: string): string {
  return site === "laptop" ? "from the laptop" : `on ${site}`;
}

// scope names each tool once with where it acts: "aws in staging, kubectl in pci-prod".
export function scope(steps: StepStatus[]): string {
  const parts = steps.map((s) => {
    const r = s.resolved ?? {};
    const target = s.tool === "aws" ? r.account_name : (r.cluster ?? r.context);
    return target ? `${s.tool} in ${target}` : s.tool;
  });
  return [...new Set(parts)].join(", ");
}

function progress(status: RunStatus): string {
  const live = status.steps.find((s) => s.state === "running" || s.state === "approved");
  if (live) return `Step ${live.step} ${live.state === "running" ? "is running" : "is approved and about to run"} ${where(status.site)}`;
  return "Nothing left to approve";
}

// RunText is the agent's account of the run: plain text, never markup.
export function RunText({ status }: { status: RunStatus }) {
  const rows: [string, string][] = [];
  if (status.evidence) rows.push(["Evidence", status.evidence]);
  if (status.expected) rows.push(["Expected", status.expected]);
  return (
    <>
      <CardText>{status.reason}</CardText>
      {rows.length > 0 && <Fields rows={rows} />}
    </>
  );
}

const STATE_TONE: Partial<Record<StepState, string>> = {
  running: "text-blue-500",
  approved: "text-blue-500",
  succeeded: "text-seafoam-700 dark:text-seafoam-500",
  failed: "text-red-600 dark:text-red-400",
  denied: "text-red-600 dark:text-red-400",
  unknown: "text-red-600 dark:text-red-400",
};

const stateLabels: Record<StepState, string> = {
  "awaiting approval": "awaiting approval",
  approved: "approved",
  running: "running",
  succeeded: "succeeded",
  failed: "failed",
  denied: "denied",
  skipped: "skipped",
  unknown: "outcome unknown",
};

export function Step({ step, next = false, onOpen }: { step: StepStatus; next?: boolean; onOpen?: () => void }) {
  const marked = unusual([...(step.argv ?? []), ...Object.values(step.resolved ?? {})]);
  return (
    <li
      className={cn(
        "rounded-md border bg-gray-25 px-2.5 py-2 text-[13px] dark:bg-white/[0.02]",
        next && "border-gray-300 dark:border-white/20",
      )}
    >
      <div className="flex items-baseline gap-2">
        <span className="text-muted-foreground tabular-nums">{step.step}</span>
        <span className="font-mono text-[12px] text-muted-foreground">{step.tool}</span>
        {step.action && <strong className="font-mono text-[12px] font-medium">{step.action}</strong>}
        <span className={cn("ml-auto text-[12px] whitespace-nowrap text-muted-foreground", STATE_TONE[step.state])}>
          {stateLabels[step.state] ?? step.state}
        </span>
      </div>
      {step.resolved && <Target tool={step.tool} resolved={step.resolved} />}
      {step.argv && <Command argv={step.argv} />}
      {marked.length > 0 && <p className="mt-1.5 text-[12px] text-yellow-700 dark:text-yellow-500">Not plain ASCII: {marked.join(", ")}</p>}
      {step.capture &&
        Object.entries(step.capture).map(([name, path]) => (
          <p key={name} className="mt-1 text-[12px] text-muted-foreground">
            captures <code className="font-mono">{`{{${name}}}`}</code> from <code className="font-mono">{path}</code>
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
      {parts.length > 0 && <p className="mt-1 text-[12px] text-muted-foreground">{parts.join(" · ")}</p>}
      {ended && step.summary && (
        <pre className="mt-1 max-h-30 overflow-auto font-mono text-[12px] leading-snug whitespace-pre-wrap text-muted-foreground [overflow-wrap:anywhere]">
          {step.summary}
        </pre>
      )}
      {onOpen && step.output_dir && (
        <button type="button" className="mt-1 cursor-pointer text-[12px] text-blue-600 hover:underline dark:text-blue-300" onClick={onOpen}>
          Open output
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
    <dl className="mt-1.5 flex flex-wrap gap-x-3.5 gap-y-0.5 text-[12px]">
      {fields
        .filter(([, v]) => v)
        .map(([label, v]) => (
          <div key={label} className="flex gap-1.5">
            <dt className="text-muted-foreground">{label}</dt>
            <dd className="font-mono [overflow-wrap:anywhere]">
              <Marked text={v!} />
            </dd>
          </div>
        ))}
    </dl>
  );
}

// Command is the step as one shell-quoted line, to read or to copy.
function Command({ argv }: { argv: string[] }) {
  return (
    <code className="mt-1.5 block rounded border bg-background px-2 py-1.5 font-mono text-[12px] leading-normal whitespace-pre-wrap select-text [overflow-wrap:anywhere]">
      <Marked text={commandLine(argv)} />
    </code>
  );
}

function Marked({ text }: { text: string }) {
  return (
    <>
      {segments(text).map((s, i) =>
        s.codePoint ? (
          <mark key={i} className="unusual-char" title={s.codePoint} data-code-point={s.invisible ? s.codePoint : undefined}>
            {s.text}
          </mark>
        ) : (
          s.text
        ),
      )}
    </>
  );
}
