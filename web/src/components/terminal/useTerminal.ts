import { useEffect, useRef, useState } from "react";
import type { OutputTarget } from "~/components/requests/Run";

export interface TerminalState {
  tab: string;
  output: OutputTarget | null;
  show: (tab: string) => void;
  showOutput: (target: OutputTarget) => void;
  onExecuting: (target: OutputTarget) => void;
  // openOn shows a run step's output on another task, once the page moves
  // to it: a ticket's run opened from its plan's page.
  openOn: (taskId: string, target: OutputTarget) => void;
}

// landOn is the output to show on arriving at taskId: the one asked for
// there, else none.
export function landOn(pending: { taskId: string; target: OutputTarget } | null, taskId: string | undefined): OutputTarget | null {
  return pending && pending.taskId === taskId ? pending.target : null;
}

function sameTarget(a: OutputTarget | null, b: OutputTarget) {
  return a !== null && a.runId === b.runId && a.step === b.step;
}

// useTerminal is which bottom tab the selected task shows, and which run step
// its runs tab follows. A step starting moves to its output, once.
export function useTerminal(taskId: string | undefined): TerminalState {
  const [tab, setTab] = useState("coder");
  // The output is kept with the task it was shown on, so the next task does
  // not see it in the render before the effect below clears it.
  const [shown, setShown] = useState<{ taskId: string | undefined; target: OutputTarget } | null>(null);
  const output = shown && shown.taskId === taskId ? shown.target : null;
  const setOutput = (target: OutputTarget | null) => setShown(target && { taskId, target });
  const pending = useRef<{ taskId: string; target: OutputTarget } | null>(null);

  useEffect(() => {
    const opened = landOn(pending.current, taskId);
    pending.current = null;
    setTab(opened ? "runs" : "coder");
    setOutput(opened);
  }, [taskId]);

  const showOutput = (target: OutputTarget) => {
    setOutput(target);
    setTab("runs");
  };
  return {
    tab,
    output,
    show: setTab,
    showOutput,
    onExecuting: (target) => {
      if (!sameTarget(output, target)) showOutput(target);
    },
    openOn: (id, target) => {
      if (id === taskId) showOutput(target);
      else pending.current = { taskId: id, target };
    },
  };
}
