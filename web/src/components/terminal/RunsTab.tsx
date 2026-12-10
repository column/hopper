import { cn } from "@/lib/utils";
import type { RunStatus, StepStatus } from "~/api/client";
import { useTaskRuns } from "~/api/queries";
import type { OutputTarget } from "~/components/requests/Run";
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

const live = (s: StepStatus) => s.state === "running" || s.state === "approved";

// RunsTab lists the steps of the task's runs that ran, or are running, here
// or on the bastion, and shows one step's output: the one picked, else the
// one running, else the newest.
export function RunsTab({ taskId, output, onOutput }: Props) {
  const runs = useTaskRuns(taskId).data ?? [];
  const items: Item[] = runs.flatMap((run) => run.steps.filter((s) => live(s) || s.output_dir).map((step) => ({ run, step })));
  const fallback = items.find((i) => live(i.step)) ?? items[0];
  const target = output ?? (fallback ? { runId: fallback.run.id, step: fallback.step.step } : null);
  if (!target) return <p className="m-auto text-[13px] text-muted-foreground">Nothing has run yet. When you approve an aws or kubectl step, its output streams here, from the laptop or the bastion.</p>;
  return (
    <div className="flex min-h-0 flex-1 gap-3">
      <ul className="no-scrollbar w-64 shrink-0 overflow-y-auto text-[12px]">
        {items.map(({ run, step }) => {
          const selected = run.id === target.runId && step.step === target.step;
          return (
            <li key={`${run.id}-${step.step}`}>
              <button
                type="button"
                onClick={() => onOutput({ runId: run.id, step: step.step })}
                className={cn(
                  "flex w-full cursor-pointer items-baseline gap-2 rounded-md px-2 py-1 text-left hover:bg-gray-50 dark:hover:bg-white/[0.04]",
                  selected && "bg-gray-100 dark:bg-white/[0.07]",
                )}
              >
                <span className="truncate font-mono">
                  {step.tool} {step.action}
                </span>
                <span className={cn("ml-auto shrink-0 text-muted-foreground", live(step) && "text-blue-500")}>
                  {run.site} · {step.state}
                </span>
              </button>
            </li>
          );
        })}
      </ul>
      <RunPane key={`${target.runId}-${target.step}`} target={target} />
    </div>
  );
}
