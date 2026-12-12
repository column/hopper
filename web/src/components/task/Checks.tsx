import { Circle, CircleCheck, CircleDot, CircleSlash, CircleX, type LucideIcon } from "lucide-react";
import { useState } from "react";
import { cn } from "@/lib/utils";
import type { Check, CheckState } from "~/api/client";
import { checkLine, checksSummary, evidenceLines } from "./checks";

const icons: Record<CheckState, { icon: LucideIcon; tone: string }> = {
  waiting: { icon: Circle, tone: "text-muted-foreground" },
  running: { icon: CircleDot, tone: "text-blue-500" },
  failed: { icon: CircleX, tone: "text-red-500" },
  passed: { icon: CircleCheck, tone: "text-seafoam-600 dark:text-seafoam-300" },
  accepted: { icon: CircleX, tone: "text-muted-foreground" },
  sent_back: { icon: CircleX, tone: "text-muted-foreground" },
  cancelled: { icon: CircleSlash, tone: "text-muted-foreground" },
};

// Checks is what proves the ticket works once live, each with its state,
// when it is due or was decided, and the first line of the coder's
// evidence, which opens to the rest.
export function Checks({ checks, now }: { checks?: Check[]; now: number }) {
  if (!checks?.length) return null;
  return (
    <div className="mt-4 first:mt-0">
      <h3 className="mb-1.5 text-meta text-muted-foreground">{checksSummary(checks)}</h3>
      <ul className="grid gap-2.5">
        {checks.map((c) => {
          const { icon: Icon, tone } = icons[c.state] ?? icons.waiting;
          return (
            <li key={c.id} className="flex items-start gap-2">
              <Icon className={cn("mt-[3px] size-3.5 shrink-0", tone)} />
              <div className="min-w-0">
                <p className="text-body [overflow-wrap:anywhere]">{c.what}</p>
                <p className="text-note text-muted-foreground">{checkLine(c, now)}</p>
                <Evidence text={c.evidence} />
              </div>
            </li>
          );
        })}
      </ul>
    </div>
  );
}

function Evidence({ text }: { text?: string }) {
  const [open, setOpen] = useState(false);
  const { first, more } = evidenceLines(text);
  if (!first) return null;
  const body = "mt-0.5 text-note text-muted-foreground [overflow-wrap:anywhere]";
  if (open) return <p className={cn(body, "whitespace-pre-wrap")}>{text?.trim()}</p>;
  return (
    <p className={body}>
      {first}
      {more && (
        <button type="button" onClick={() => setOpen(true)} className="ml-1.5 text-blue-600 underline-offset-2 hover:underline dark:text-blue-300">
          more
        </button>
      )}
    </p>
  );
}
