import type { ConfigSetting } from "../../api/client";

export interface SettingGroup {
  group: string;
  settings: ConfigSetting[];
}

// groupSettings keeps the daemon's order: its groups as they first appear,
// each with its settings in order.
export function groupSettings(settings: ConfigSetting[]): SettingGroup[] {
  const groups: SettingGroup[] = [];
  for (const s of settings) {
    let g = groups.find((x) => x.group === s.group);
    if (!g) {
      g = { group: s.group, settings: [] };
      groups.push(g);
    }
    g.settings.push(s);
  }
  return groups;
}

export function settingKey(s: { path: string[] }): string {
  return s.path.join(".");
}

// shown is a value as one line of text: a list joined by commas.
export function shown(v: ConfigSetting["value"] | undefined): string {
  if (Array.isArray(v)) return v.join(", ");
  if (v === undefined) return "";
  return String(v);
}

// typed is what Ben typed as the setting's value: a list split at commas, a
// number for an int. An int that is not a whole number stays text, so the
// daemon says what it takes.
export function typed(s: ConfigSetting, text: string): ConfigSetting["value"] {
  if (s.kind === "list") return text.split(",").map((x) => x.trim()).filter(Boolean);
  if (s.kind === "int") return /^-?\d+$/.test(text.trim()) ? Number(text.trim()) : text;
  return text.trim();
}

// toggled is a choices setting with one option added or taken out, in the
// options' order.
export function toggled(s: ConfigSetting, option: string): string[] {
  const on = new Set(Array.isArray(s.value) ? s.value : []);
  if (on.has(option)) on.delete(option);
  else on.add(option);
  return (s.options ?? []).filter((o) => on.has(o));
}
