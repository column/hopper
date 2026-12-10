import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { Kbd } from "@/components/ui/kbd";
import { cn } from "@/lib/utils";
import { type Row, type SettingName, setSetting, type View } from "~/api/client";
import { keys } from "~/api/queries";
import { ErrorText } from "~/components/requests/common";
import { useKeys } from "~/lib/keys";
import { flipped, toggleFor, toggles, toggleTitle } from "./toggles";

// TaskSettings are the task's toggles in one row under its title: agent
// review, and whether Ben is asked before the PR, for reviewers and before the
// merge. Shift and a toggle's letter flips it.
export function TaskSettings({ row }: { row: Row }) {
  const client = useQueryClient();
  const [sending, setSending] = useState<SettingName | null>(null);
  const [error, setError] = useState("");
  const settings = row.settings;

  const flip = async (name: SettingName) => {
    if (!settings || sending) return;
    setSending(name);
    setError("");
    try {
      const next = await setSetting(row.id, name, !settings[name]);
      client.setQueryData<View>(keys.view, (v) => v && { ...v, rows: v.rows.map((r) => (r.id === row.id ? { ...r, settings: next } : r)) });
      void client.invalidateQueries({ queryKey: keys.view });
      void client.invalidateQueries({ queryKey: keys.task(row.id) });
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setSending(null);
    }
  };

  useKeys((e) => {
    const t = toggleFor(e);
    if (!t || !settings || sending) return false;
    void flip(t.name);
    return true;
  });

  if (!settings) return null;
  const shown = sending ? flipped(settings, sending) : settings;
  return (
    <>
      <div role="group" aria-label="Task settings" className="mt-2.5 flex flex-wrap items-center gap-1.5">
        {toggles.map((t) => {
          const on = shown[t.name];
          return (
            <button
              key={t.name}
              type="button"
              role="switch"
              aria-checked={on}
              title={toggleTitle(t, shown)}
              disabled={sending !== null}
              onClick={() => void flip(t.name)}
              className={cn(
                "inline-flex h-6 items-center gap-1.5 rounded-full border px-2 text-[12px] transition-colors disabled:cursor-wait",
                on
                  ? "border-blue-200 bg-blue-50 text-blue-800 dark:border-blue-400/30 dark:bg-blue-400/10 dark:text-blue-100"
                  : "border-gray-200 bg-transparent text-muted-foreground dark:border-white/10",
              )}
            >
              <span className={cn("size-1.5 rounded-full", on ? "bg-blue-500" : "bg-gray-300 dark:bg-white/20")} aria-hidden />
              {t.label}
              <Kbd className="h-4 min-w-4 bg-transparent px-0.5 text-[11px]">⇧{t.key}</Kbd>
            </button>
          );
        })}
      </div>
      {error && <ErrorText>{error}</ErrorText>}
    </>
  );
}
