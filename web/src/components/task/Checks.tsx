import { Circle, CircleCheck, CircleDot, CircleSlash, CircleX, type LucideIcon } from "lucide-react";
import { cn } from "@/lib/utils";
import type { Check, CheckState } from "~/api/client";
import { checkLine, checksSummary } from "./checks";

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
// when it is due or was decided, and the coder's evidence.
export function Checks({ checks, now }: { checks?: Check[]; now: number }) {
  if (!checks?.length) return null;
  return (
    <div>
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
                {c.evidence && <p className="mt-0.5 text-note whitespace-pre-wrap text-muted-foreground [overflow-wrap:anywhere]">{c.evidence}</p>}
              </div>
            </li>
          );
        })}
      </ul>
    </div>
  );
}
