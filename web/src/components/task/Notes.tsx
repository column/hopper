import { ArrowUpRight } from "lucide-react";
import { cn } from "@/lib/utils";
import type { Note } from "~/api/client";
import { age } from "~/lib/time";

const quietTitle: Partial<Record<Note["state"], string>> = {
  nudged: "The agent was told to read this in its ticket",
  info: "For your information; nothing to do",
};

// Notes are what reached the task from outside, newest first (the daemon lists
// them oldest first). A nudged or info note is greyed: the agent reads it in
// its ticket, or it asks nothing, so Ben need not act on it.
export function Notes({ notes, now }: { notes: Note[]; now: number }) {
  if (notes.length === 0) return null;
  const newest = [...notes].reverse();
  return (
    <div className="mt-6">
      <h3 className="mb-1.5 text-[12px] text-muted-foreground">Notes</h3>
      <ul className="grid gap-3">
        {newest.map((n) => (
          <li key={n.id} title={quietTitle[n.state]} className={cn("text-[13px]", quietTitle[n.state] && "text-muted-foreground")}>
            <p className="text-[12px] text-muted-foreground">
              {n.url ? (
                <a href={n.url} target="_blank" rel="noreferrer" className="inline-flex items-center gap-0.5 underline-offset-2 hover:text-foreground hover:underline">
                  {meta(n, now)}
                  <ArrowUpRight className="size-3" />
                </a>
              ) : (
                meta(n, now)
              )}
            </p>
            <p className="mt-0.5 line-clamp-4 whitespace-pre-wrap [overflow-wrap:anywhere]">{n.source === "ci_failed" ? `${n.body} failed` : n.body}</p>
          </li>
        ))}
      </ul>
    </div>
  );
}

function meta(n: Note, now: number) {
  return `${n.author || n.source} · ${age(n.created_at, now)}`;
}
