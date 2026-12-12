import { useQueryClient } from "@tanstack/react-query";
import { ChevronRight, Eye, X } from "lucide-react";
import { useState } from "react";
import {
  type Doc,
  removeClip,
  removeLink,
  setDocHidden,
  settlePRComments,
} from "~/api/client";
import { keys } from "~/api/queries";

export const isHidden = (d: Doc) => !!d.hidden_at;

// useTaskEdit hides or shows a task's docs, removes its links and clips, and
// sends or dismisses its PR comments, then reads
// the task again. A failure is kept for the caller to show.
export function useTaskEdit(taskId: string) {
  const client = useQueryClient();
  const [error, setError] = useState("");
  const run = async (fn: () => Promise<unknown>) => {
    setError("");
    try {
      await fn();
      void client.invalidateQueries({ queryKey: keys.task(taskId) });
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };
  return {
    error,
    hide: (id: string) => run(() => setDocHidden(id, true)),
    show: (id: string) => run(() => setDocHidden(id, false)),
    unlink: (url: string) => run(() => removeLink(taskId, url)),
    unclip: (label: string) => run(() => removeClip(taskId, label)),
    settlePRComments: (send: boolean) =>
      run(() => settlePRComments(taskId, send)),
  };
}

// RemoveButton is the × beside an item, shown while the row is hovered or
// focused (the row has the group class).
export function RemoveButton({
  label,
  onClick,
  className = "",
}: {
  label: string;
  onClick: () => void;
  className?: string;
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      title={label}
      aria-label={label}
      className={`shrink-0 rounded p-0.5 text-gray-400 opacity-0 hover:bg-gray-100 hover:text-gray-700 focus-visible:opacity-100 group-hover:opacity-100 dark:hover:bg-white/10 dark:hover:text-gray-200 ${className}`}
    >
      <X className="size-3.5" />
    </button>
  );
}

// HiddenDocs is a fold for the docs and images put away, by Ben or an agent,
// each of which can be shown again.
export function HiddenDocs({ taskId, docs }: { taskId: string; docs: Doc[] }) {
  const [open, setOpen] = useState(false);
  const edit = useTaskEdit(taskId);
  const hidden = docs
    .filter(isHidden)
    .sort(
      (a, b) => Date.parse(b.hidden_at ?? "") - Date.parse(a.hidden_at ?? ""),
    );
  if (hidden.length === 0) return null;
  return (
    <div className="mt-4 text-meta text-muted-foreground">
      <button
        type="button"
        onClick={() => setOpen(!open)}
        aria-expanded={open}
        className="flex items-center gap-1 hover:text-foreground"
      >
        <ChevronRight
          className={`size-3.5 transition-transform ${open ? "rotate-90" : ""}`}
        />
        {hidden.length} hidden
      </button>
      {open && (
        <ul className="mt-1.5 grid gap-1">
          {hidden.map((d) => (
            <li key={d.id} className="flex min-w-0 items-center gap-2">
              <span className="truncate">{d.title || d.id}</span>
              <span className="shrink-0">{d.kind}</span>
              <button
                type="button"
                onClick={() => void edit.show(d.id)}
                className="ml-auto flex shrink-0 items-center gap-1 text-blue-600 hover:underline dark:text-blue-300"
              >
                <Eye className="size-3.5" /> Show
              </button>
            </li>
          ))}
        </ul>
      )}
      {edit.error && <p className="mt-1 text-red-600">{edit.error}</p>}
    </div>
  );
}
