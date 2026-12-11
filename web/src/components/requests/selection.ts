import type { StepState, StepStatus } from "../../api/client";

// finished is a run with every step at its end, so nothing is left to watch.
export function finished(steps: StepStatus[]): boolean {
  const live: StepState[] = ["awaiting approval", "approved", "running"];
  return steps.length > 0 && steps.every((s) => !live.includes(s.state));
}

// pending are the steps still waiting on Ben's decision.
export function pending(steps: StepStatus[]): StepStatus[] {
  return steps.filter((s) => s.state === "awaiting approval");
}

// toggle selects or leaves out step n, if it is waiting on Ben.
export function toggle(steps: StepStatus[], selected: ReadonlySet<number>, n: number): Set<number> {
  const next = new Set(selected);
  if (!pending(steps).some((s) => s.step === n)) return next;
  if (next.has(n)) next.delete(n);
  else next.add(n);
  return next;
}

// blocked says why the selection cannot run: a selected step reads a value
// that only a skipped step captures. hopper up refuses the same selection.
export function blocked(steps: StepStatus[], selected: ReadonlySet<number>): string {
  const lost = new Map<string, number>();
  for (const s of pending(steps)) {
    const chosen = selected.has(s.step);
    if (chosen) {
      for (const name of s.uses ?? []) {
        const from = lost.get(name);
        if (from !== undefined) return `Step ${s.step} uses {{${name}}}, which step ${from} captures; select step ${from} too`;
      }
    }
    for (const name of Object.keys(s.capture ?? {})) {
      if (chosen) lost.delete(name);
      else lost.set(name, s.step);
    }
  }
  return "";
}
