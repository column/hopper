import { useEffect, useState } from "react";
import type { OutputTarget } from "~/components/requests/Run";

export interface TerminalState {
  tab: string;
  output: OutputTarget | null;
  show: (tab: string) => void;
  showOutput: (target: OutputTarget) => void;
  onExecuting: (target: OutputTarget) => void;
}

function sameTarget(a: OutputTarget | null, b: OutputTarget) {
  return a !== null && a.runId === b.runId && a.step === b.step;
}

// useTerminal is which bottom tab the selected task shows, and which run step
// its runs tab follows. A step starting moves to its output, once.
export function useTerminal(taskId: string | undefined): TerminalState {
  const [tab, setTab] = useState("coder");
  const [output, setOutput] = useState<OutputTarget | null>(null);

  useEffect(() => {
    setTab("coder");
    setOutput(null);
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
  };
}
