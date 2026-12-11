import { ArrowUpRight, CircleX } from "lucide-react";
import type { Note, PRView } from "~/api/client";
import { ciText } from "~/components/requests/pulls";
import { reviewsText } from "./stage";

const tone: Record<string, string> = {
  passing: "text-seafoam-700 dark:text-seafoam-300",
  failing: "text-red-700 dark:text-red-300",
};

// CI is the PR's checks as GitHub was last read, the ones failing now, each
// linked to the newest failure of it that reached the task, and who reviewed.
export function CI({ pr, notes }: { pr?: PRView; notes: Note[] }) {
  if (!pr || pr.number === 0) return null;
  const runs = new Map<string, string>();
  for (const n of notes) if (n.source === "ci_failed" && n.url) runs.set(n.body, n.url);
  return (
    <div>
      <h3 className="mb-1 text-meta text-muted-foreground">PR</h3>
      <a href={pr.url} target="_blank" rel="noreferrer" className="inline-flex items-center gap-0.5 text-body underline-offset-2 hover:underline">
        <span className={tone[pr.ci]}>{ciText(pr.ci)}</span>
        <span className="text-muted-foreground">&nbsp;· PR #{pr.number}</span>
        <ArrowUpRight className="size-3 text-muted-foreground" />
      </a>
      {reviewsText(pr).map((line) => (
        <p key={line} className="mt-1 text-note text-muted-foreground [overflow-wrap:anywhere]">
          {line}
        </p>
      ))}
      {pr.failing.length > 0 && (
        <ul className="mt-1.5 grid gap-1 text-note">
          {pr.failing.map((name) => {
            const url = runs.get(name);
            return (
              <li key={name} className="flex items-start gap-2 [overflow-wrap:anywhere]">
                <CircleX className="mt-[3px] size-3.5 shrink-0 text-red-500" />
                {url ? (
                  <a href={url} target="_blank" rel="noreferrer" className="inline-flex items-center gap-0.5 underline-offset-2 hover:underline">
                    {name}
                    <ArrowUpRight className="size-3 text-muted-foreground" />
                  </a>
                ) : (
                  name
                )}
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}
