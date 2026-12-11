import { Check, Copy } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import type { Clip } from "~/api/client";
import { RemoveButton, useTaskEdit } from "~/review/hide";
import { copyText } from "./copy";

// Clips is text the task's agents left for Ben to paste on his laptop, such
// as a Slack message: a click on one copies it.
export function Clips({ taskId, clips }: { taskId: string; clips: Clip[] }) {
  const edit = useTaskEdit(taskId);
  if (clips.length === 0) return null;
  return (
    <div className="mt-4 first:mt-0">
      <h3 className="mb-1.5 text-meta text-muted-foreground">Clipboard</h3>
      <ul className="grid gap-2">
        {clips.map((c) => (
          <ClipItem key={c.label} clip={c} onRemove={() => void edit.unclip(c.label)} />
        ))}
      </ul>
      {edit.error && <p className="mt-1 text-meta text-red-600">{edit.error}</p>}
    </div>
  );
}

function ClipItem({ clip, onRemove }: { clip: Clip; onRemove: () => void }) {
  const [state, setState] = useState<"idle" | "copied" | "failed">("idle");
  const timer = useRef<number | undefined>(undefined);
  useEffect(() => () => clearTimeout(timer.current), []);
  const copy = async () => {
    const ok = await copyText(clip.text);
    setState(ok ? "copied" : "failed");
    clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setState("idle"), 1500);
  };
  return (
    <li className="group overflow-hidden rounded-md border bg-gray-25 dark:bg-white/[0.02]">
      <div className="flex min-w-0 items-center gap-2 border-b px-2.5 py-1">
        <span className="min-w-0 flex-1 truncate text-note font-medium" title={clip.label}>
          {clip.label}
        </span>
        <RemoveButton label={`Remove ${clip.label}`} onClick={onRemove} />
        <Button
          variant="ghost"
          size="xs"
          onClick={() => void copy()}
          aria-label={`Copy ${clip.label}`}
          className={state === "copied" ? "text-green-600 dark:text-green-500" : state === "failed" ? "text-red-600" : ""}
        >
          {state === "copied" ? <Check /> : <Copy />}
          {state === "copied" ? "Copied" : state === "failed" ? "Not copied" : "Copy"}
        </Button>
      </div>
      {/* A click copies, unless it ends a selection of part of the text. */}
      <pre
        onClick={() => {
          if (!window.getSelection()?.toString()) void copy();
        }}
        title="Click to copy"
        className="max-h-60 cursor-copy overflow-auto px-2.5 py-2 font-sans text-note whitespace-pre-wrap [overflow-wrap:anywhere]"
      >
        {clip.text}
      </pre>
    </li>
  );
}
