import type { ReactNode } from "react";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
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
    return <p className="text-[13px] text-muted-foreground">No parents are tracked. Track one with New parent (p).</p>;
  }
  return (
    <Select value={value} onValueChange={onChange}>
      <SelectTrigger size="sm" variant="outline" className="w-full min-w-0 font-normal">
        <SelectValue />
      </SelectTrigger>
      <SelectContent position="popper" align="start">
        {parents.map((p) => (
          <SelectItem key={p.id} value={p.id}>
            {parentLabel(p)}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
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
