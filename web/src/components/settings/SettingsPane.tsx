import { useQueryClient } from "@tanstack/react-query";
import { ChevronRight } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { cn } from "@/lib/utils";
import { type ConfigSetting, setConfigSetting, setSwitchMode, type SwitchMode } from "~/api/client";
import { useLive } from "~/api/live";
import { keys, useConfigSettings } from "~/api/queries";
import { setThemeChoice, type ThemeChoice, useThemeChoice } from "~/app/theme";
import { Action, ErrorText } from "~/components/requests/common";
import { BastionClock } from "~/components/status/Bastion";
import { Connection } from "~/components/status/Tailnet";
import { useKeys } from "~/lib/keys";
import { arrange, type RepoSettings, settingKey, shown, toggled, typed } from "./settings";

// UNSET stands for an optional choice left to its default: the select can't
// hold an empty value.
const UNSET = "__unset";

// SettingsPane is every setting hopper has: the daemon's few changed day to
// day, a row per repo, this laptop's, then the rest of the daemon's config
// file folded under Advanced. A change saves at once; one the daemon reads
// only at start says so.
export function SettingsPane({ now, onClose }: { now: number; onClose: () => void }) {
  const settings = useConfigSettings();
  const arranged = useMemo(() => (settings.data ? arrange(settings.data) : null), [settings.data]);
  const [advanced, setAdvanced] = useState(false);

  useKeys((e) => {
    if (e.key !== "Escape") return false;
    onClose();
    return true;
  });

  return (
    <div className="no-scrollbar h-full overflow-y-auto px-6 pt-5 pb-10">
      <div className="flex items-baseline gap-3">
        <h2 className="text-page font-medium text-blue-800 dark:text-white">Settings</h2>
        <Action keyLabel="esc" label="Close" className="ml-auto" onClick={onClose} />
      </div>
      <p className="mt-1.5 text-note text-muted-foreground">
        Changes save at once. The daemon's go into its config.yaml, comments kept.
      </p>
      {settings.error && <ErrorText className="mt-6">Could not read the daemon's settings: {settings.error.message}</ErrorText>}
      {arranged?.basic.map((g) => (
        <Section key={g.group} title={g.group}>
          {g.settings.map((s) => (
            <ConfigRow key={settingKey(s)} setting={s} />
          ))}
        </Section>
      ))}
      {arranged && arranged.repos.length > 0 && (
        <Section title="Repos">
          {arranged.repos.map((r) => (
            <RepoRow key={r.repo} repo={r} />
          ))}
        </Section>
      )}
      <Laptop now={now} />
      {arranged && arranged.advanced.length > 0 && (
        <section className="mt-7 max-w-3xl">
          <button type="button" aria-expanded={advanced} onClick={() => setAdvanced(!advanced)} className="flex items-center gap-1 text-body font-medium">
            <ChevronRight className={cn("size-4 transition-transform", advanced && "rotate-90")} aria-hidden />
            Advanced
          </button>
          {advanced &&
            arranged.advanced.map((g) => (
              <Section key={g.group} title={g.group} sub>
                {g.settings.map((s) => (
                  <ConfigRow key={settingKey(s)} setting={s} />
                ))}
              </Section>
            ))}
        </section>
      )}
    </div>
  );
}

function Section({ title, sub, children }: { title: string; sub?: boolean; children: React.ReactNode }) {
  return (
    <section className={cn("max-w-3xl", sub ? "mt-5" : "mt-7")}>
      <h3 className={sub ? "text-note text-muted-foreground" : "text-body font-medium"}>{title}</h3>
      <div className="mt-2 divide-y rounded-md border bg-gray-50/70 dark:bg-white/[0.035]">{children}</div>
    </section>
  );
}

function Row({ label, help, badge, error, children }: { label: string; help?: string; badge?: React.ReactNode; error?: string; children: React.ReactNode }) {
  return (
    <div className="grid grid-cols-[minmax(0,15rem)_minmax(0,1fr)] items-start gap-x-6 px-4 py-3">
      <div className="min-w-0 pt-1">
        <div className="flex flex-wrap items-center gap-2 text-note">
          {label}
          {badge}
        </div>
        {help && <p className="mt-0.5 text-meta text-muted-foreground">{help}</p>}
      </div>
      <div className="min-w-0">
        {children}
        {error && <ErrorText className="mt-1.5">{error}</ErrorText>}
      </div>
    </div>
  );
}

const THEMES: { value: ThemeChoice; label: string }[] = [
  { value: "system", label: "System" },
  { value: "light", label: "Light" },
  { value: "dark", label: "Dark" },
];

const MODES: { value: SwitchMode; label: string }[] = [
  { value: "ask", label: "Ask" },
  { value: "auto", label: "Auto" },
];

// Laptop is what hopper up keeps on this laptop, and how it is connected.
function Laptop({ now }: { now: number }) {
  const theme = useThemeChoice();
  const { page, link, tailnet, bastion } = useLive();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const mode = async (m: SwitchMode) => {
    setBusy(true);
    setError("");
    try {
      await setSwitchMode(m);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Section title="This laptop">
      <Row label="Appearance" help="System follows macOS.">
        <Segmented options={THEMES} value={theme} onChange={setThemeChoice} />
      </Row>
      {tailnet && (
        <Row label="Tailnet switch" help="Whether hopper asks before it moves this laptop to another tailnet for an approved run." error={error}>
          <Segmented options={MODES} value={tailnet.mode} disabled={busy} onChange={(m) => void mode(m)} />
        </Row>
      )}
      <Row label="Connection">
        <p className="pt-1 text-note text-muted-foreground">
          <Connection page={page} link={link} tailnet={tailnet} />
          {tailnet && ` · on ${tailnet.current ?? "no tailnet"}`}
          {tailnet && tailnet.current !== tailnet.home && ` · home is ${tailnet.home}`}
        </p>
      </Row>
      {bastion && bastion.state !== "down" && (
        <Row label="Bastion">
          <p className="pt-1 text-note text-muted-foreground">
            <BastionClock status={bastion} now={now} />
          </p>
        </Row>
      )}
    </Section>
  );
}

// useSave saves one setting of the daemon's config file.
function useSave(setting: ConfigSetting) {
  const client = useQueryClient();
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const save = async (value: ConfigSetting["value"]) => {
    setSaving(true);
    setError("");
    try {
      const next = await setConfigSetting(setting.path, value);
      client.setQueryData(keys.settings, next);
      void client.invalidateQueries({ queryKey: keys.view });
      void client.invalidateQueries({ queryKey: keys.repos });
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setSaving(false);
    }
  };
  return { saving, error, save: (v: ConfigSetting["value"]) => void save(v) };
}

// ConfigRow edits one setting of the daemon's config file.
function ConfigRow({ setting }: { setting: ConfigSetting }) {
  const { saving, error, save } = useSave(setting);
  const badge = !setting.live && (
    <span
      className={cn("rounded px-1.5 text-mini", setting.running !== undefined ? "bg-amber-100 text-amber-800 dark:bg-amber-400/15 dark:text-amber-300" : "bg-gray-100 text-muted-foreground dark:bg-white/[0.06]")}
      title={setting.running !== undefined ? `Saved; the daemon runs with ${shown(setting.running) || "none"} until it restarts` : "The daemon reads this when it starts"}
    >
      {setting.running !== undefined ? `after restart · now ${shown(setting.running) || "none"}` : "after restart"}
    </span>
  );
  return (
    <Row label={setting.label} help={setting.help} badge={badge} error={error}>
      <Control setting={setting} saving={saving} onSave={save} />
    </Row>
  );
}

// RepoRow is one repo's basic settings side by side; the rest are under
// Advanced.
function RepoRow({ repo }: { repo: RepoSettings }) {
  return (
    <Row label={repo.repo}>
      <div className="flex flex-wrap items-start gap-x-6 gap-y-2">
        {repo.settings.map((s) => (
          <RepoSetting key={settingKey(s)} setting={s} />
        ))}
      </div>
    </Row>
  );
}

function RepoSetting({ setting }: { setting: ConfigSetting }) {
  const { saving, error, save } = useSave(setting);
  return (
    <div className="min-w-0">
      <div className="flex items-center gap-2">
        <span className="text-meta text-muted-foreground">{setting.label}</span>
        <Control setting={setting} saving={saving} onSave={save} />
      </div>
      {error && <ErrorText className="mt-1.5">{error}</ErrorText>}
    </div>
  );
}

function Control({ setting, saving, onSave }: { setting: ConfigSetting; saving: boolean; onSave: (v: ConfigSetting["value"]) => void }) {
  switch (setting.kind) {
    case "bool":
      return <Switch on={setting.value === true} disabled={saving} label={setting.label} onChange={onSave} />;
    case "choice": {
      const options = (setting.options ?? []).map((o) => ({ value: o, label: o || unsetLabel(setting) }));
      if (options.length <= 4) return <Segmented options={options} value={String(setting.value)} disabled={saving} onChange={onSave} />;
      return (
        <Select value={setting.value === "" ? UNSET : String(setting.value)} disabled={saving} onValueChange={(v) => onSave(v === UNSET ? "" : v)}>
          <SelectTrigger size="sm" variant="outline" aria-label={setting.label} className="min-w-48 font-normal">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {options.map((o) => (
              <SelectItem key={o.value || UNSET} value={o.value || UNSET}>
                {o.label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      );
    }
    case "choices":
      return (
        <div className="flex flex-wrap gap-1.5" role="group" aria-label={setting.label}>
          {(setting.options ?? []).map((o) => {
            const on = Array.isArray(setting.value) && setting.value.includes(o);
            return (
              <button
                key={o}
                type="button"
                aria-pressed={on}
                disabled={saving}
                onClick={() => onSave(toggled(setting, o))}
                className={cn(
                  "rounded-md border px-2.5 py-1 text-note disabled:cursor-wait",
                  on ? "border-blue-500 bg-blue-50 text-blue-800 dark:bg-blue-500/15 dark:text-blue-200" : "text-muted-foreground hover:text-foreground",
                )}
              >
                {o}
              </button>
            );
          })}
        </div>
      );
    default:
      return <TextControl setting={setting} saving={saving} onSave={onSave} />;
  }
}

function unsetLabel(s: ConfigSetting): string {
  const key = settingKey(s);
  if (key === "agents.reviewer.harness") return "not the coder's";
  if (key.startsWith("agents.") && key.endsWith(".model")) return "default";
  return "none";
}

// TextControl saves when Ben presses enter or leaves the field; escape puts
// back the saved value.
function TextControl({ setting, saving, onSave }: { setting: ConfigSetting; saving: boolean; onSave: (v: ConfigSetting["value"]) => void }) {
  const saved = shown(setting.value);
  const [text, setText] = useState(saved);
  // sent is the text last saved, so the blur that follows enter does not
  // save it again.
  const sent = useRef(saved);
  useEffect(() => {
    setText(saved);
    sent.current = saved;
  }, [saved]);
  const commit = () => {
    const t = text.trim();
    if (t === saved || t === sent.current) return;
    sent.current = t;
    onSave(typed(setting, text));
  };
  const hint = setting.kind === "list" ? "comma-separated" : setting.kind === "duration" ? "30s, 5m, 1h" : undefined;
  return (
    <Input
      inputSize="sm"
      aria-label={setting.label}
      placeholder={hint}
      value={text}
      disabled={saving}
      inputMode={setting.kind === "int" ? "numeric" : undefined}
      className={cn(setting.kind === "int" || setting.kind === "duration" ? "w-28" : "w-full", "font-mono")}
      onChange={(e) => setText(e.target.value)}
      onBlur={commit}
      onKeyDown={(e) => {
        if (e.key === "Enter") {
          e.preventDefault();
          commit();
        }
        if (e.key === "Escape") {
          e.stopPropagation();
          setText(saved);
          (e.target as HTMLInputElement).blur();
        }
      }}
    />
  );
}

function Segmented<T extends string>({ options, value, disabled, onChange }: { options: { value: T; label: string }[]; value: T; disabled?: boolean; onChange: (v: T) => void }) {
  return (
    <div className="inline-flex rounded-md border p-0.5" role="radiogroup">
      {options.map((o) => (
        <button
          key={o.value}
          type="button"
          role="radio"
          aria-checked={o.value === value}
          disabled={disabled}
          onClick={() => o.value !== value && onChange(o.value)}
          className={cn(
            "rounded px-2.5 py-0.5 text-note disabled:cursor-wait",
            o.value === value ? "bg-gray-100 font-medium text-foreground dark:bg-white/10" : "text-muted-foreground hover:text-foreground",
          )}
        >
          {o.label}
        </button>
      ))}
    </div>
  );
}

function Switch({ on, disabled, label, onChange }: { on: boolean; disabled?: boolean; label: string; onChange: (v: boolean) => void }) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={on}
      aria-label={label}
      disabled={disabled}
      onClick={() => onChange(!on)}
      className="mt-1 disabled:cursor-wait"
    >
      <span className={cn("relative block h-4 w-7 rounded-full transition-colors", on ? "bg-blue-500" : "bg-gray-200 dark:bg-white/15")} aria-hidden>
        <span className={cn("absolute top-0.5 size-3 rounded-full bg-white transition-[left]", on ? "left-3.5" : "left-0.5")} />
      </span>
    </button>
  );
}
