import { useQueryClient } from "@tanstack/react-query";
import { PanelRightClose, SlidersHorizontal } from "lucide-react";
import { useState } from "react";
import { Kbd } from "@/components/ui/kbd";
import { cn } from "@/lib/utils";
import { type Row, type SettingName, setSetting, type View } from "~/api/client";
import { keys } from "~/api/queries";
import { ErrorText } from "~/components/requests/common";
import { useKeys } from "~/lib/keys";
import { flipped, toggleFor, toggles, toggleTitle } from "./toggles";

// OPEN keeps whether Ben left the settings rail open, across tasks and reloads.
const OPEN = "hopper-settings-open";

// TaskSettings are the task's toggles in a rail beside its pane, folded to an
// icon until Ben opens it over the pane's edge: agent review, and whether Ben is asked before the
// PR, for reviewers and before the merge. Shift and a toggle's letter flips
// it, open or folded.
export function TaskSettings({ row }: { row: Row }) {
  const client = useQueryClient();
  const [sending, setSending] = useState<SettingName | null>(null);
  const [error, setError] = useState("");
  const [open, setOpenState] = useState(() => localStorage.getItem(OPEN) === "1");
  const setOpen = (v: boolean) => {
    localStorage.setItem(OPEN, v ? "1" : "0");
    setOpenState(v);
  };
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
      setOpen(true);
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
  if (!open) {
    return (
      <div className="flex w-10 shrink-0 flex-col items-center border-l pt-4">
        <button
          type="button"
          title="Task settings"
          aria-label="Task settings"
          aria-expanded={false}
          onClick={() => setOpen(true)}
          className="rounded p-1.5 text-muted-foreground hover:bg-gray-100 hover:text-foreground dark:hover:bg-white/[0.08]"
        >
          <SlidersHorizontal className="size-4" />
        </button>
      </div>
    );
  }
  return (
    <div className="relative w-10 shrink-0 border-l">
      <div className="absolute top-0 right-0 z-10 flex h-full w-60 flex-col border-l bg-background px-4 pt-4 shadow-[-8px_0_24px_-12px_rgb(0_0_0/0.18)]">
        <div className="mb-3 flex items-center justify-between">
          <h3 className="text-[12px] text-muted-foreground">Settings</h3>
          <button
            type="button"
            title="Hide settings"
            aria-label="Hide settings"
            aria-expanded
            onClick={() => setOpen(false)}
            className="rounded p-1 text-muted-foreground hover:bg-gray-100 hover:text-foreground dark:hover:bg-white/[0.08]"
          >
            <PanelRightClose className="size-4" />
          </button>
        </div>
        <div role="group" aria-label="Task settings" className="grid gap-1">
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
                className="flex items-center gap-2 rounded px-1.5 py-1 text-left text-[13px] hover:bg-gray-100 disabled:cursor-wait dark:hover:bg-white/[0.06]"
              >
                <span className={cn("relative h-3.5 w-6 shrink-0 rounded-full transition-colors", on ? "bg-blue-500" : "bg-gray-200 dark:bg-white/15")} aria-hidden>
                  <span className={cn("absolute top-0.5 size-2.5 rounded-full bg-white transition-[left]", on ? "left-3" : "left-0.5")} />
                </span>
                <span className={cn("min-w-0 flex-1", !on && "text-muted-foreground")}>{t.label}</span>
                <Kbd className="h-4 min-w-4 bg-transparent px-0.5 text-[11px]">⇧{t.key}</Kbd>
              </button>
            );
          })}
        </div>
        {error && <ErrorText>{error}</ErrorText>}
      </div>
    </div>
  );
}
