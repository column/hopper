import { ArrowUpRight, Send } from "lucide-react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import type { Note } from "~/api/client";
import { useTaskEdit } from "~/review/hide";
import { age } from "~/lib/time";
import { BlockView } from "~/review/Blocks";
import { githubMarkdown } from "~/review/github";
import { type Block, splitBlocks } from "~/review/markdown";

// bodyBlocks caps how much of a long note shows; the rest is a link away.
const bodyBlocks = 6;

const quietTitle: Partial<Record<Note["state"], string>> = {
  nudged: "The agent was told to read this in its ticket",
  info: "For your information; nothing to do",
  sent: "Sent to the coder",
  dismissed: "Dismissed",
};

// PRComments are the PR's review comments, newest first, with the new ones
// sent to the coder or dismissed together. Apps' chatter never reaches here:
// the daemon drops it.
export function PRComments({
  taskId,
  notes,
  now,
}: {
  taskId: string;
  notes: Note[];
  now: number;
}) {
  const edit = useTaskEdit(taskId);
  const comments = notes.filter((n) => n.source === "pr_comments").reverse();
  if (comments.length === 0) return null;
  const fresh = comments.filter((n) => n.state === "new").length;
  return (
    <div>
      <div className="mb-1.5 flex items-center gap-2">
        <h3 className="flex-1 text-meta text-muted-foreground">PR comments</h3>
        {fresh > 0 && (
          <>
            <Button
              variant="ghost"
              size="xs"
              onClick={() => void edit.settlePRComments(false)}
            >
              Dismiss
            </Button>
            <Button
              variant="secondary"
              size="xs"
              onClick={() => void edit.settlePRComments(true)}
            >
              <Send />
              {fresh === 1 ? "Send to coder" : `Send ${fresh} to coder`}
            </Button>
          </>
        )}
      </div>
      <NoteList notes={comments} now={now} />
      {edit.error && (
        <p className="mt-1 text-meta text-red-600">{edit.error}</p>
      )}
    </div>
  );
}

// Notes are what else reached the task from outside, newest first (the daemon
// lists them oldest first): not CI's, which the CI section shows, nor PR
// comments, which PRComments shows. A nudged or info note is greyed: the agent
// reads it in its ticket, or it asks nothing, so Ben need not act on it.
export function Notes({ notes, now }: { notes: Note[]; now: number }) {
  const newest = notes
    .filter((n) => n.source !== "ci_failed" && n.source !== "pr_comments")
    .reverse();
  if (newest.length === 0) return null;
  return (
    <div>
      <h3 className="mb-1.5 text-meta text-muted-foreground">Notes</h3>
      <NoteList notes={newest} now={now} />
    </div>
  );
}

function NoteList({ notes, now }: { notes: Note[]; now: number }) {
  return (
    <ul className="grid gap-3">
      {notes.map((n) => {
        const title = quietTitle[n.state];
        return (
          <li
            key={n.id}
            title={title}
            className={cn("text-note", title && "text-muted-foreground")}
          >
            <p className="text-meta text-muted-foreground">
              {n.url ? (
                <a
                  href={n.url}
                  target="_blank"
                  rel="noreferrer"
                  className="inline-flex items-center gap-0.5 underline-offset-2 hover:text-foreground hover:underline"
                >
                  {meta(n, now)}
                  <ArrowUpRight className="size-3" />
                </a>
              ) : (
                meta(n, now)
              )}
            </p>
            <NoteBody note={n} />
          </li>
        );
      })}
    </ul>
  );
}

// NoteBody renders a note as markdown with the review surface's safe reader,
// so no HTML a comment carries reaches the page.
function NoteBody({ note }: { note: Note }) {
  // A heading in a comment reads as a bold line at the note's size.
  const blocks = splitBlocks(githubMarkdown(note.body)).map((b): Block =>
    b.kind === "heading"
      ? { ...b, kind: "paragraph", text: `**${b.text}**` }
      : b,
  );
  const more = blocks.length > bodyBlocks;
  return (
    <div className="mt-0.5 grid gap-1 [overflow-wrap:anywhere]">
      {blocks.slice(0, bodyBlocks).map((b) => (
        <BlockView key={b.from} block={b} />
      ))}
      {more &&
        (note.url ? (
          <a
            href={note.url}
            target="_blank"
            rel="noreferrer"
            className="text-meta text-muted-foreground underline-offset-2 hover:text-foreground hover:underline"
          >
            More
          </a>
        ) : (
          <p className="text-meta text-muted-foreground">…</p>
        ))}
    </div>
  );
}

const sourceNames: Record<string, string> = {
  pr_comments: "GitHub",
  linear: "Linear",
};

// meta is who a note is from and when.
function meta(n: Note, now: number) {
  return `${n.author || (sourceNames[n.source] ?? n.source)} · ${age(n.created_at, now)}`;
}
