import type { ReactNode } from "react";
import { cn } from "@/lib/utils";
import type { Parent } from "~/api/client";
import { parentLabel } from "./parents";

export function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <label className="grid gap-1.5">
      <span className="text-[12px] text-muted-foreground">{label}</span>
      {children}
    </label>
  );
}

interface ParentSelectProps {
  parents: Parent[];
  value: string;
  onChange: (id: string) => void;
}

export function ParentSelect({ parents, value, onChange }: ParentSelectProps) {
  if (parents.length === 0) {
    return <p className="text-[13px] text-muted-foreground">No parents are tracked. Track one: hopper parent track ENG-123</p>;
  }
  return (
    <select
      value={value}
      onChange={(e) => onChange(e.target.value)}
      className={cn(
        "h-8 w-full min-w-0 rounded-lg bg-[rgb(87_90_100/0.04)] px-2.5 text-sm text-gray-600 outline-none",
        "inset-shadow-input focus-visible:bg-white focus-visible:ring-3 focus-visible:ring-blue-500/15 dark:bg-input/30 dark:text-gray-100",
      )}
    >
      {parents.map((p) => (
        <option key={p.id} value={p.id}>
          {parentLabel(p)}
        </option>
      ))}
    </select>
  );
}

// submitKeys sends a form with ⏎ from a one-line field or ⌘⏎ from a text box,
// and leaves it with esc.
export function submitKeys(onSubmit: () => void, onCancel: () => void, multiline = false) {
  return (e: React.KeyboardEvent) => {
    if (e.nativeEvent.isComposing) return;
    if (e.key === "Escape") {
      e.preventDefault();
      onCancel();
    } else if (e.key === "Enter" && (!multiline || e.metaKey)) {
      e.preventDefault();
      onSubmit();
    }
  };
}
