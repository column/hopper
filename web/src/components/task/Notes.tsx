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
            {n.source === "ci_failed" ? <p className="mt-0.5 [overflow-wrap:anywhere]">{n.body} failed</p> : <NoteBody note={n} />}
          </li>
        ))}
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

function meta(n: Note, now: number) {
  return `${n.author || n.source} · ${age(n.created_at, now)}`;
}
