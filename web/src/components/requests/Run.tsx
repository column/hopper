import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { cn } from "@/lib/utils";
import { Kbd } from "@/components/ui/kbd";
import {
  approveRun,
  denyRun,
  finalState,
  type HTTPView,
  type Request,
  type Resolved,
  type RunStatus,
  type ScriptView,
  type StepState,
  type StepStatus,
} from "~/api/client";
import { useLive } from "~/api/live";
import { keys, useRun } from "~/api/queries";
import { useKeys } from "~/lib/keys";
import { commandLine } from "~/lib/shell";
import { byteSize, segments, unusual } from "~/lib/text";
import { BarRow, InBar } from "~/components/action/bar";
import { Action, BarActions, ErrorText, Status, TextBox } from "./common";
import { blocked, pending, toggle } from "./selection";

// A denial's reason is at most this long.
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

export function Run({ request, active, onExecuting, onOpen, onDecided }: Props) {
  const client = useQueryClient();
  const run = useRun(request.id);
  const status = run.data ?? null;
  const [choice, setChoice] = useState<{ key: string; steps: Set<number> } | null>(null);
  const [denying, setDenying] = useState(false);
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");

  const executing = status?.steps.find((s) => s.state === "running" || s.state === "approved");
  useEffect(() => {
    if (executing) onExecuting({ runId: request.id, step: executing.step });
  }, [request.id, executing?.step]);

  // Every step waiting on Ben starts selected, and again whenever the run
  // shown changes.
  const shown = status ? `${status.digest}:${status.next}` : "";
  const open = status ? pending(status.steps) : [];
  const selected = choice?.key === shown ? choice.steps : new Set(open.map((s) => s.step));
  const flip = (n: number) => status && setChoice({ key: shown, steps: toggle(status.steps, selected, n) });

  // A refused decision shows the run as it is now, so a run that changed
  // since it was shown must be read and decided again.
  const decide = async (call: () => Promise<RunStatus>) => {
    setSending(true);
    setError("");
    try {
      const decided = await call();
      client.setQueryData(keys.run(request.id), decided);
      if (pending(decided.steps).length === 0) onDecided?.();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      void client.invalidateQueries({ queryKey: keys.run(request.id) });
    } finally {
      setSending(false);
    }
  };

  const waiting = status !== null && status.next > 0 && !sending && !denying;
  const chosen = open.filter((s) => selected.has(s.step)).map((s) => s.step);
  const stuck = status ? status.problem || blocked(status.steps, selected) : "";
  const approve = () => {
    if (!status || chosen.length === 0 || stuck) return;
    void decide(() => approveRun(status.id, status.digest ?? "", chosen));
  };

  useKeys((e) => {
    if (!active || !waiting || !status) return false;
    if (e.key === "d") {
      setDenying(true);
      return true;
    }
    if (e.key === "a") {
      approve();
      return true;
    }
    if (/^[1-9]$/.test(e.key) && open.some((s) => s.step === Number(e.key))) {
      flip(Number(e.key));
      return true;
    }
    return false;
  }, true);

  if (!status) return run.error ? <ErrorText className="mt-0">{run.error.message}</ErrorText> : null;

  return (
    <div>
      <p className="text-[14px] leading-5 whitespace-pre-wrap [overflow-wrap:anywhere]">{status.summary}</p>
      {[status.warning, status.waiting].filter(Boolean).map((note) => (
        <p key={note} className="mt-1.5 text-[12px] text-muted-foreground">
          {note}
        </p>
      ))}
      <ol className="mt-3 grid gap-1.5">
        {status.steps.map((s) => {
          const choosing = waiting && s.state === "awaiting approval";
          return (
            <Step
              key={s.step}
              step={s}
              steps={status.steps}
              choosing={choosing}
              selected={selected.has(s.step)}
              onToggle={choosing ? () => flip(s.step) : undefined}
              onOpen={() => onOpen({ runId: status.id, step: s.step })}
            />
          );
        })}
      </ol>
      {active && (
        <InBar>
          {denying && !sending ? (
            <TextBox
              label="Why not? Your reason goes to the agent"
              limit={denyReasonLimit}
              onCancel={() => setDenying(false)}
              onSend={(text) => {
                setDenying(false);
                void decide(() => denyRun(status.id, text));
              }}
            />
          ) : waiting ? (
            <RunActions status={status} chosen={chosen} total={open.length} stuck={stuck} onApprove={approve} onDeny={() => setDenying(true)} />
          ) : (
            !sending && <p className="text-[13px] text-muted-foreground">{progress(status)}</p>
          )}
          <Status sending={sending} error={error} />
        </InBar>
      )}
    </div>
  );
}

interface ActionsProps {
  status: RunStatus;
  chosen: number[];
  total: number;
  stuck: string;
  onApprove: () => void;
  onDeny: () => void;
}

// RunActions approves the selected steps exactly as shown, and says which
// run, where, and which are skipped. A run this laptop cannot run can only be
// denied; one waiting for the bastion's targets says so in the task's bar.
function RunActions({ status, chosen, total, stuck, onApprove, onDeny }: ActionsProps) {
  const { bastion } = useLive();
  const awaitsTargets = status.site === "bastion" && bastion !== null && !bastion.knows_targets;
  const skipped = status.steps.filter((s) => s.state === "awaiting approval" && !chosen.includes(s.step)).map((s) => s.step);
  const what =
    skipped.length === 0
      ? `Run ${total === 1 ? "this step" : `all ${total} steps`} ${where(status.site)}`
      : `Run ${steps(chosen)} ${where(status.site)}; ${steps(skipped)} ${skipped.length === 1 ? "is" : "are"} skipped and never run`;
  return (
    <BarActions>
      {status.problem && !awaitsTargets && <ErrorText className="mt-0">Can't approve: {status.problem}</ErrorText>}
      {!status.problem && stuck && <ErrorText className="mt-0">{stuck}</ErrorText>}
      {!status.problem && (
        <BarRow button={<Action keyLabel="a" label="Approve" primary disabled={!!stuck || chosen.length === 0} onClick={onApprove} />}>
          {chosen.length === 0 ? "Select a step to run, or deny the run" : what}
          {neverGrantable(status.steps.filter((s) => chosen.includes(s.step)))}
          {total > 1 && <span className="block text-[12px]">Click a step or press its number to skip it</span>}
        </BarRow>
      )}
      <BarRow button={<Action keyLabel="d" label="Deny" onClick={onDeny} />}>Run nothing; write why, and the agent gets your reason</BarRow>
    </BarActions>
  );
}

function steps(ns: number[]): string {
  return ns.length === 1 ? `step ${ns[0]}` : `steps ${ns.slice(0, -1).join(", ")} and ${ns[ns.length - 1]}`;
}

// neverGrantable says when no grant can cover a selected step, so approving
// it now is the only way it runs.
function neverGrantable(chosen: StepStatus[]): string {
  const never = chosen.filter((s) => s.never_grantable).map((s) => s.step);
  if (never.length === 0) return "";
  return `. No grant can cover ${steps(never)}; ${never.length === 1 ? "it is" : "they are"} approved every time`;
}

function where(site: string): string {
  return site === "laptop" ? "from the laptop" : `on the ${site}`;
}

function progress(status: RunStatus): string {
  const live = status.steps.find((s) => s.state === "running" || s.state === "approved");
  if (live) return `${title(live)}: ${live.state === "running" ? "running" : "approved, about to run"} ${where(status.site)}`;
  return "Nothing left to approve";
}

// title is the step's short name; a run from before titles names its tool.
export function title(step: StepStatus): string {
  if (step.title) return step.title;
  if (step.script) return `script ${step.script.file}`;
  if (step.http) return `${step.http.method} request`;
  return [step.tool, step.action].filter(Boolean).join(" ");
}

const STATE_TONE: Partial<Record<StepState, string>> = {
  running: "text-blue-500",
  approved: "text-blue-500",
  succeeded: "text-seafoam-700 dark:text-seafoam-500",
  failed: "text-red-600 dark:text-red-400",
  denied: "text-red-600 dark:text-red-400",
  unknown: "text-red-600 dark:text-red-400",
};

export const stateLabels: Record<StepState, string> = {
  "awaiting approval": "",
  approved: "approved",
  running: "running",
  succeeded: "ran",
  failed: "failed",
  denied: "denied",
  skipped: "skipped",
  omitted: "skipped",
  unknown: "outcome unknown",
};

export function stateTone(state: StepState): string | undefined {
  return STATE_TONE[state];
}

interface StepProps {
  step: StepStatus;
  steps: StepStatus[];
  choosing: boolean;
  selected: boolean;
  onToggle?: () => void;
  onOpen?: () => void;
}

// Step is the step's title over its command. While Ben decides, a click or
// its number selects it or skips it.
function Step({ step, steps, choosing, selected, onToggle, onOpen }: StepProps) {
  const skipped = choosing && !selected;
  return (
    <li
      onClick={onToggle}
      aria-selected={choosing ? selected : undefined}
      className={cn(
        "rounded-md border bg-gray-25 px-2.5 py-2 text-[13px] dark:bg-white/[0.02]",
        choosing && "cursor-pointer hover:border-gray-300 dark:hover:border-white/20",
        skipped && "opacity-45",
      )}
    >
      <div className="flex items-baseline gap-2">
        {choosing && step.step <= 9 && (
          <Kbd className={cn("self-center", selected && "bg-blue-500 text-white dark:bg-blue-500")}>{step.step}</Kbd>
        )}
        <span className={cn("font-medium [overflow-wrap:anywhere]", skipped && "line-through")}>{title(step)}</span>
        <span className={cn("ml-auto text-[12px] whitespace-nowrap text-muted-foreground", STATE_TONE[step.state])}>
          {skipped ? "skip" : stateLabels[step.state]}
        </span>
      </div>
      <StepCommand step={step} steps={steps} />
      <Outcome step={step} onOpen={onOpen} />
    </li>
  );
}

// StepCommand is what the step runs, exactly: its command line, its http
// call, or its script and the files beside it.
export function StepCommand({ step, steps = [] }: { step: StepStatus; steps?: StepStatus[] }) {
  const marked = unusual(
    [
      ...(step.argv ?? []),
      ...Object.values(step.resolved ?? {}),
      ...Object.values(step.capture ?? {}),
      ...(step.http ? [step.http.url] : []),
      ...(step.script?.files.map((f) => f.name) ?? []),
    ],
    [step.script?.text ?? "", step.http?.body ?? ""],
  );
  return (
    <>
      {step.http ? <Call http={step.http} /> : step.argv && <Command argv={step.argv} />}
      {step.resolved && !step.http && !step.script && <Lands tool={step.tool} resolved={step.resolved} argv={step.argv ?? []} />}
      {step.script && <Script script={step.script} />}
      <Bindings step={step} steps={steps} />
      {marked.length > 0 && <p className="mt-1.5 text-[12px] text-yellow-700 dark:text-yellow-500">Not plain ASCII: {marked.join(", ")}</p>}
    </>
  );
}

// Bindings are the values a step captures and the ones it uses, each with
// the JSON path it is read from, since a later step's target can hang on it.
function Bindings({ step, steps }: { step: StepStatus; steps: StepStatus[] }) {
  const lines: string[] = Object.entries(step.capture ?? {}).map(([name, path]) => `captures {{${name}}} from ${path}`);
  for (const name of step.uses ?? []) {
    const from = steps.filter((s) => s.step < step.step && s.capture && name in s.capture).at(-1);
    if (from) lines.push(`uses {{${name}}} from step ${from.step}: ${from.capture![name]}`);
  }
  return lines.map((line) => (
    <p key={line} className="mt-1 font-mono text-[11px] text-muted-foreground [overflow-wrap:anywhere]">
      <Marked text={line} />
    </p>
  ));
}

// Withheld says the agent was told only that the step's output was withheld;
// Ben still reads it here.
export function Withheld({ step }: { step: StepStatus }) {
  if (!step.withheld) return null;
  return <p className="mt-1 text-[12px] text-muted-foreground">Output withheld from the agent: it looked like a card number or a credential</p>;
}

function Outcome({ step, onOpen }: { step: StepStatus; onOpen?: () => void }) {
  if (!finalState(step.state) || step.state === "omitted") return null;
  const parts: string[] = [];
  if (step.exit_code !== undefined) parts.push(`exit ${step.exit_code}`);
  if (step.started_at && step.ended_at) parts.push(duration(Date.parse(step.ended_at) - Date.parse(step.started_at)));
  return (
    <>
      {parts.length > 0 && <p className="mt-1 text-[12px] text-muted-foreground">{parts.join(" · ")}</p>}
      <Withheld step={step} />
      {step.summary && (
        <pre className="mt-1 max-h-30 overflow-auto font-mono text-[12px] leading-snug whitespace-pre-wrap text-muted-foreground [overflow-wrap:anywhere]">
          {step.summary}
        </pre>
      )}
      {onOpen && step.output_dir && (
        <button
          type="button"
          className="mt-1 cursor-pointer text-[12px] text-blue-600 hover:underline dark:text-blue-300"
          onClick={(e) => {
            e.stopPropagation();
            onOpen();
          }}
        >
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

// Lands is where the step's profile or context resolves on this site, past
// what its command line already says: the account and role, or the cluster,
// its API server and namespace. The digest covers it, so a change after Ben
// approves stops the step.
function Lands({ tool, resolved: r, argv }: { tool: string; resolved: Resolved; argv: string[] }) {
  const parts =
    tool === "aws"
      ? [r.account_name && r.account_id ? `${r.account_name} ${r.account_id}` : (r.account_name ?? r.account_id), r.role, r.region]
      : [r.cluster, r.server, r.namespace && `namespace ${r.namespace}`];
  const said = new Set(argv);
  const text = parts.filter((p) => p && !said.has(p.replace(/^namespace /, ""))).join(" · ");
  if (!text) return null;
  return (
    <p className="mt-1 font-mono text-[11px] text-muted-foreground [overflow-wrap:anywhere]">
      <Marked text={text} />
    </p>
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

// Script is the whole script, scrolled and never cut short, and the files it
// runs beside.
function Script({ script }: { script: ScriptView }) {
  return (
    <>
      <p className="mt-1.5 text-[12px] text-muted-foreground [overflow-wrap:anywhere]">
        runs beside{" "}
        {script.files.map((f, i) => (
          <span key={f.name}>
            {i > 0 && ", "}
            <code className="font-mono text-foreground">
              <Marked text={f.name} />
            </code>{" "}
            {byteSize(f.size)}
          </span>
        ))}
      </p>
      <Block label={script.file}>{script.text}</Block>
    </>
  );
}

// Call is an http step: its method and full URL, and the body it sends.
function Call({ http }: { http: HTTPView }) {
  return (
    <>
      <code className="mt-1.5 block rounded border bg-background px-2 py-1.5 font-mono text-[12px] leading-normal whitespace-pre-wrap select-text [overflow-wrap:anywhere]">
        <strong className="font-medium">{http.method}</strong> <Marked text={http.url} />
      </code>
      {http.body ? <Block label="body">{http.body}</Block> : <p className="mt-1 text-[12px] text-muted-foreground">no body</p>}
    </>
  );
}

function Block({ label, children }: { label: string; children: string }) {
  return (
    <figure className="mt-1.5 overflow-hidden rounded border bg-background">
      <figcaption className="border-b px-2 py-1 font-mono text-[11px] text-muted-foreground">{label}</figcaption>
      <pre className="max-h-80 overflow-auto px-2 py-1.5 font-mono text-[12px] leading-normal select-text">
        <Marked text={children} multiline />
      </pre>
    </figure>
  );
}

function Marked({ text, multiline = false }: { text: string; multiline?: boolean }) {
  return (
    <>
      {segments(text, multiline).map((s, i) =>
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
