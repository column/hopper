import type { SettingName, TaskSettings } from "../../api/client";

// Toggle is one of a task's settings as the task pane shows it: a short
// label, the shifted key that flips it, and what on and off mean.
export interface Toggle {
  name: SettingName;
  label: string;
  key: string;
  on: string;
  off: string;
}

export const toggles: Toggle[] = [
  {
    name: "agent_review",
    label: "Agent review",
    key: "A",
    on: "A reviewer agent reviews the work before it comes to you",
    off: "The work comes to you when the coder finishes, with no agent review",
  },
  {
    name: "before_pr",
    label: "Ask before PR",
    key: "P",
    on: "You review the diff before the coder opens the PR",
    off: "The coder opens the PR without asking you",
  },
  {
    name: "before_reviewers",
    label: "Ask for reviewers",
    key: "R",
    on: "You pick who reviews the PR",
    off: "hopper asks reviewbot, then the code owners, without asking you",
  },
  {
    name: "before_merge",
    label: "Ask before merge",
    key: "M",
    on: "You merge the PR",
    off: "hopper merges once GitHub shows it approved and green; branch protection still applies",
  },
];

// toggleFor is the toggle a key press flips: shift and the toggle's letter.
export function toggleFor(e: { key: string; shiftKey: boolean }): Toggle | undefined {
  if (!e.shiftKey) return undefined;
  return toggles.find((t) => t.key === e.key.toUpperCase());
}

// toggleTitle says what the toggle does now and what pressing it would do.
export function toggleTitle(t: Toggle, settings: TaskSettings): string {
  const on = settings[t.name];
  return `${t.label}: ${on ? "on" : "off"}. ${on ? t.on : t.off}. Shift+${t.key} turns it ${on ? "off" : "on"}.`;
}

// flipped is settings with one toggle flipped, shown until the daemon answers.
export function flipped(settings: TaskSettings, name: SettingName): TaskSettings {
  return { ...settings, [name]: !settings[name] };
}
