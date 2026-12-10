import { ArrowUpRight } from "lucide-react";
import { cn } from "@/lib/utils";
import type { Note } from "~/api/client";
import { age } from "~/lib/time";
import { BlockView } from "~/review/Blocks";
import { githubMarkdown } from "~/review/github";
import { type Block, splitBlocks } from "~/review/markdown";

// bodyBlocks caps how much of a long note shows; the rest is a link away.
const bodyBlocks = 6;

const quietTitle: Partial<Record<Note["state"], string>> = {
  nudged: "The agent was told to read this in its ticket",
  info: "For your information; nothing to do",
};

const passedTitle = "CI has passed since";

// Notes are what reached the task from outside, newest first (the daemon lists
// them oldest first). A nudged or info note is greyed: the agent reads it in
// its ticket, or it asks nothing, so Ben need not act on it. So is a failed
// check once the PR's CI passes.
export function Notes({ notes, now, ci }: { notes: Note[]; now: number; ci?: string }) {
  if (notes.length === 0) return null;
  const newest = [...notes].reverse();
  return (
    <div className="mt-6">
      <h3 className="mb-1.5 text-[12px] text-muted-foreground">Notes</h3>
      <ul className="grid gap-3">
        {newest.map((n) => {
          const title = n.source === "ci_failed" && ci === "passing" ? passedTitle : quietTitle[n.state];
          return (
          <li key={n.id} title={title} className={cn("text-[13px]", title && "text-muted-foreground")}>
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
            {n.source === "ci_failed" ? <p className="mt-0.5 [overflow-wrap:anywhere]">{n.body} failed</p> : <NoteBody note={n} />}
          </li>
          );
        })}
      </ul>
    </div>
  );
}

// NoteBody renders a note as markdown with the review surface's safe reader,
// so no HTML a comment carries reaches the page.
function NoteBody({ note }: { note: Note }) {
  // A heading in a comment reads as a bold line at the note's size.
  const blocks = splitBlocks(githubMarkdown(note.body)).map((b): Block => (b.kind === "heading" ? { ...b, kind: "paragraph", text: `**${b.text}**` } : b));
  const more = blocks.length > bodyBlocks;
  return (
    <div className="mt-0.5 grid gap-1 [overflow-wrap:anywhere]">
      {blocks.slice(0, bodyBlocks).map((b) => (
        <BlockView key={b.from} block={b} />
      ))}
      {more &&
        (note.url ? (
          <a href={note.url} target="_blank" rel="noreferrer" className="text-[12px] text-muted-foreground underline-offset-2 hover:text-foreground hover:underline">
            More
          </a>
        ) : (
          <p className="text-[12px] text-muted-foreground">…</p>
        ))}
    </div>
  );
}

const sourceNames: Record<string, string> = { ci_failed: "CI", pr_comments: "GitHub", linear: "Linear" };

// meta is who a note is from and when. A failed check is from CI, with the
// app that ran it.
function meta(n: Note, now: number) {
  const source = sourceNames[n.source] ?? n.source;
  const who = n.source === "ci_failed" ? (n.author ? `CI · ${n.author}` : "CI") : n.author || source;
  return `${who} · ${age(n.created_at, now)}`;
}
