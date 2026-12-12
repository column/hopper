import { useEffect, useRef } from "react";
import { cn } from "@/lib/utils";
import { finalState, type RunStatus, type StepStatus } from "~/api/client";
import { useTaskRuns } from "~/api/queries";
import { duration, type OutputTarget, StepCommand, stateLabels, stateTone, title, Withheld } from "~/components/requests/Run";
import { RunPane } from "./RunPane";

interface Props {
  taskId: string;
  output: OutputTarget | null;
  onOutput: (target: OutputTarget) => void;
}

interface Item {
  run: RunStatus;
  step: StepStatus;
}

const started = (s: StepStatus) => s.state === "running" || (finalState(s.state) && !!s.output_dir);
const keyOf = (runId: string, step: number) => `${runId}-${step}`;

// RunsTab is every step Ben approved for the task, in order: its title and
// the command exactly as it ran. A step he left out of a run he approved is
// listed where it was, as left out, so the run reads whole. One step streams its output: the one picked,
// else the one running, else the latest; the others show their state, so the
// page holds one output stream open at most.
export function RunsTab({ taskId, output, onOutput }: Props) {
  const runs = useTaskRuns(taskId).data ?? [];
  const items: Item[] = runs.flatMap((run) => {
    const shown = run.steps.filter((s) => s.state === "approved" || started(s));
    if (shown.length === 0) return [];
    return run.steps.filter((s) => shown.includes(s) || s.state === "omitted").map((step) => ({ run, step }));
  });
  const list = useRef<HTMLOListElement>(null);
  const fallback = items.find((i) => i.step.state === "running") ?? items.filter((i) => started(i.step)).at(-1);
  const shown = output ? keyOf(output.runId, output.step) : fallback ? keyOf(fallback.run.id, fallback.step.step) : "";

  useEffect(() => {
    if (shown) list.current?.querySelector(`[data-step="${shown}"]`)?.scrollIntoView({ block: "nearest" });
  }, [shown, items.length]);

  if (items.length === 0) {
    return <p className="m-auto text-note text-muted-foreground">Nothing has run yet. When you approve a step, its output streams here, from the laptop, the bastion or the proxy.</p>;
  }
  return (
    <ol ref={list} className="no-scrollbar grid min-h-0 flex-1 content-start gap-4 overflow-y-auto pr-1">
      {items.map(({ run, step }) => {
        const key = keyOf(run.id, step.step);
        if (step.state === "omitted") {
          return (
            <li key={key} data-step={key} className="text-note text-muted-foreground">
              <p className="font-medium">{title(step)}</p>
              <p className="mt-1 text-meta">left out: you approved the run without this step, so it never ran</p>
            </li>
          );
        }
        return (
          <li key={key} data-step={key} className="text-note">
            <p className="font-medium">
              {title(step)}
              {step.run_grant_id && <span className="ml-2 text-meta font-normal text-muted-foreground">granted by {step.run_grant_id}</span>}
              {step.decision === "plan_read" && <span className="ml-2 text-meta font-normal text-muted-foreground">started by the plan's reads</span>}
            </p>
            <StepCommand step={step} />
            <Withheld step={step} />
            {!started(step) ? (
              <p className="mt-1.5 text-meta text-muted-foreground">approved, waiting to start</p>
            ) : key === shown ? (
              <RunPane target={{ runId: run.id, step: step.step }} />
            ) : (
              <p className="mt-1.5 flex gap-2 text-meta text-muted-foreground">
                <span className={cn(stateTone(step.state))}>{stateLine(step)}</span>
                <button
                  type="button"
                  className="cursor-pointer text-blue-600 hover:underline dark:text-blue-300"
                  onClick={() => onOutput({ runId: run.id, step: step.step })}
                >
                  Show output
                </button>
              </p>
            )}
          </li>
        );
      })}
    </ol>
  );
}

function stateLine(step: StepStatus): string {
  const parts = [stateLabels[step.state] || step.state];
  if (step.exit_code !== undefined) parts.push(`exit ${step.exit_code}`);
  if (step.started_at && step.ended_at) parts.push(duration(Date.parse(step.ended_at) - Date.parse(step.started_at)));
  return parts.join(" · ");
}
