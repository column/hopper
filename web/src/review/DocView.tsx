import { useMemo, useState } from "react";
import { Link, useNavigate } from "react-router";
import { Button } from "@/components/ui/button";
import { Kbd } from "@/components/ui/kbd";
import { cn } from "@/lib/utils";
import type { Doc, Thread as ThreadShape } from "~/api/client";
import { useCommentChange, useDocRaw, useSendComments } from "~/api/queries";
import { ErrorText } from "~/components/requests/common";
import { useKeys } from "~/lib/keys";
import { type Anchor, blockFor, blockSelection, commentable, diffRowFor, diffSelection, parseDiff, type RowKind, type Selection } from "./anchors";
import { BlockView } from "./Blocks";
import { calloutParts, sameCallout, sameTable, splitBlocks, tableRows } from "./markdown";
import { type Change, Editor, Thread } from "./Thread";

interface Props {
  taskId: string;
  doc: Doc;
  docs: Doc[];
  threads: ThreadShape[];
}

const kindLabel: Record<Doc["kind"], string> = { markdown: "Document", image: "Image", diff: "Diff" };

// Past this many lines a diff shows its start and points at the raw file.
const shownLines = 10000;

// DocView is a doc an agent showed, in the middle pane: Ben selects lines in
// the gutter (shift-click extends), drafts a comment on them, and sees his
// threads where they sit.
export function DocView({ taskId, doc, docs, threads }: Props) {
  const mutation = useCommentChange(taskId);
  const send = useSendComments(taskId);
  const change: Change = (c) => mutation.mutateAsync(c);
  const own = threads.filter((t) => t.doc_id === doc.id);
  const drafts = threads.reduce((n, t) => n + t.comments.filter((c) => c.state === "draft").length, 0);
  const earlier = doc.kind === "diff" ? threads.filter((t) => t.doc_id !== doc.id && docs.some((d) => d.id === t.doc_id && d.kind === "diff")) : [];
  const raw = `/api/docs/${encodeURIComponent(doc.id)}/raw`;
  const navigate = useNavigate();
  const brief = `/tasks/${encodeURIComponent(taskId)}`;

  // Escape goes back to the brief; in a comment box it cancels the box.
  useKeys((e) => {
    if (e.key !== "Escape") return false;
    navigate(brief);
    return true;
  });

  return (
    <div className="no-scrollbar h-full overflow-y-auto px-6 pt-4 pb-8">
      <p className="flex items-baseline gap-3 text-meta text-muted-foreground">
        <Link to={brief} className="text-blue-600 hover:underline dark:text-blue-300">
          ← Brief
        </Link>
        <Kbd className="-ml-2">esc</Kbd>
        <span>
          {kindLabel[doc.kind]}
          {doc.round > 0 && ` · round ${doc.round}`}
        </span>
        {drafts > 0 && (
          <Button type="button" size="xs" variant="primary" className="-my-1 self-center" disabled={send.isPending} onClick={() => send.mutate()}>
            {drafts === 1 ? "Send 1 comment" : `Send ${drafts} comments`}
          </Button>
        )}
        <a className="ml-auto text-blue-600 hover:underline dark:text-blue-300" href={raw} target="_blank" rel="noreferrer">
          Raw
        </a>
      </p>
      {send.error && <ErrorText>{send.error.message}</ErrorText>}
      <h2 className="mt-1 mb-3 text-heading font-medium text-blue-800 [overflow-wrap:anywhere] dark:text-white">
        {doc.title || doc.id}
      </h2>
      {doc.kind === "image" ? (
        <ImageDoc doc={doc} src={raw} threads={own} change={change} />
      ) : (
        <TextDoc doc={doc} threads={own} change={change} />
      )}
      {earlier.length > 0 && (
        <section className="mt-6">
          <h3 className="mb-1 text-note font-medium">Earlier rounds</h3>
          <p className="mb-1 text-meta text-muted-foreground">Threads on an earlier diff, with the lines they were on</p>
          {earlier.map((t) => (
            <Thread key={t.id} thread={t} change={change} quote place={placeOn(docs.find((d) => d.id === t.doc_id), t.anchor)} />
          ))}
        </section>
      )}
    </div>
  );
}

function ImageDoc({ doc, src, threads, change }: { doc: Doc; src: string; threads: ThreadShape[]; change: Change }) {
  const [composing, setComposing] = useState(false);
  return (
    <div>
      <img src={src} alt={doc.title} className="max-w-full rounded border" />
      {threads.map((t) => (
        <Thread key={t.id} thread={t} change={change} />
      ))}
      <div className="mt-2">
        {composing ? (
          <Editor
            label="Comment on this image"
            onSave={async (body) => {
              await change({ op: "draft", d: { doc_id: doc.id, anchor: {}, body } });
              setComposing(false);
            }}
            onCancel={() => setComposing(false)}
          />
        ) : (
          <button type="button" className="text-note text-blue-600 hover:underline dark:text-blue-300" onClick={() => setComposing(true)}>
            Comment on this image
          </button>
        )}
      </div>
    </div>
  );
}

interface Range {
  start: number;
  end: number;
}

// Rows is what a text doc shows, one row per markdown block or diff line,
// with how to select rows and where each thread goes.
interface Rows {
  count: number;
  select: (start: number, end: number) => Selection | null;
  rowFor: (a: Anchor) => number;
  canStart: (i: number) => boolean;
  rowClass?: (i: number) => string;
}

function TextDoc({ doc, threads, change }: { doc: Doc; threads: ThreadShape[]; change: Change }) {
  const text = useDocRaw(doc.id);
  if (text.error) return <ErrorText>{text.error.message}</ErrorText>;
  if (text.data === undefined) return <p className="text-meta text-muted-foreground">Loading…</p>;
  if (text.data === "") return <p className="text-meta text-muted-foreground">Empty</p>;
  return doc.kind === "diff" ? <DiffDoc doc={doc} text={text.data} threads={threads} change={change} /> : <MarkdownDoc doc={doc} text={text.data} threads={threads} change={change} />;
}

interface BodyProps {
  doc: Doc;
  text: string;
  threads: ThreadShape[];
  change: Change;
}

function MarkdownDoc({ doc, text, threads, change }: BodyProps) {
  const { blocks, lines } = useMemo(() => ({ blocks: calloutParts(tableRows(splitBlocks(text))), lines: text.replace(/\r\n?/g, "\n").split("\n") }), [text]);
  const rows: Rows = {
    count: blocks.length,
    select: (s, e) => blockSelection(blocks, lines, s, e),
    rowFor: (a) => blockFor(blocks, a),
    canStart: () => true,
    // A table's rows sit against each other, their borders overlapping, so a
    // row after a thread keeps its top border; a callout's parts join into one
    // box; other blocks are spaced apart.
    rowClass: (i) => (i === 0 ? "" : sameTable(blocks[i - 1], blocks[i]) ? "-mt-px" : sameCallout(blocks[i - 1], blocks[i]) ? "" : "mt-2"),
  };
  return (
    <Commentable doc={doc} rows={rows} threads={threads} change={change} className="text-body leading-relaxed">
      {(i) => <BlockView block={blocks[i]} />}
    </Commentable>
  );
}

const LINE_TONE: Record<RowKind, string> = {
  file: "mt-3 font-semibold first:mt-0",
  hunk: "text-blue-600 dark:text-blue-300",
  add: "bg-seafoam-50 text-seafoam-800 dark:bg-seafoam-500/10 dark:text-seafoam-300",
  del: "bg-red-50 text-red-700 dark:bg-red-500/10 dark:text-red-300",
  meta: "text-muted-foreground",
  context: "",
};

function DiffDoc({ doc, text, threads, change }: BodyProps) {
  const all = useMemo(() => parseDiff(text), [text]);
  const shown = all.slice(0, shownLines);
  const rows: Rows = {
    count: shown.length,
    select: (s, e) => diffSelection(shown, s, e),
    rowFor: (a) => diffRowFor(shown, a),
    canStart: (i) => commentable(shown[i]),
  };
  return (
    <>
      <Commentable doc={doc} rows={rows} threads={threads} change={change} className="rounded border bg-background py-1 font-mono text-meta leading-snug">
        {(i) => (
          <div className={cn("flex min-h-[1lh]", LINE_TONE[shown[i].kind])}>
            <span className="w-10 shrink-0 pr-1 text-right text-muted-foreground/70 tabular-nums select-none">{shown[i].old ?? ""}</span>
            <span className="w-10 shrink-0 pr-2 text-right text-muted-foreground/70 tabular-nums select-none">{shown[i].new ?? ""}</span>
            <span className="min-w-0 whitespace-pre-wrap [overflow-wrap:anywhere]">{shown[i].text}</span>
          </div>
        )}
      </Commentable>
      {all.length > shown.length && <p className="mt-1 text-meta text-muted-foreground">{all.length - shown.length} more lines; open Raw for the rest</p>}
    </>
  );
}

interface CommentableProps {
  doc: Doc;
  rows: Rows;
  threads: ThreadShape[];
  change: Change;
  className?: string;
  children: (i: number) => React.ReactNode;
}

// Commentable lays rows out with a gutter to select them, the comment box
// under the selection, and each thread under the row it is on. A thread whose
// lines are not in the doc shows at the top.
function Commentable({ doc, rows, threads, change, className, children }: CommentableProps) {
  const [range, setRange] = useState<Range | null>(null);
  const [draft, setDraft] = useState("");
  const clear = () => {
    setRange(null);
    setDraft("");
  };
  const placed = new Map<number, ThreadShape[]>();
  const loose: ThreadShape[] = [];
  for (const t of threads) {
    const i = rows.rowFor(t.anchor);
    if (i < 0) loose.push(t);
    else placed.set(i, [...(placed.get(i) ?? []), t]);
  }
  const lo = range ? Math.min(range.start, range.end) : -1;
  const hi = range ? Math.max(range.start, range.end) : -1;
  const selection = range ? rows.select(range.start, range.end) : null;

  const pick = (i: number, extend: boolean) => {
    if (extend && range) setRange({ start: range.start, end: i });
    else if (rows.canStart(i)) setRange({ start: i, end: i });
  };

  return (
    <>
      {loose.map((t) => (
        <Thread key={t.id} thread={t} change={change} quote place={where(t.anchor)} />
      ))}
      <div className={className}>
        {Array.from({ length: rows.count }, (_, i) => (
          <div key={i} className={rows.rowClass?.(i)}>
            <div className={cn("group relative flex", i >= lo && i <= hi && "bg-blue-500/10 shadow-[inset_2px_0_0_var(--color-blue-500)]")}>
              <button
                type="button"
                aria-label="Comment on this line"
                tabIndex={-1}
                disabled={!rows.canStart(i) && !range}
                onClick={(e) => pick(i, e.shiftKey)}
                className="w-5 shrink-0 cursor-pointer text-center font-sans text-note leading-none text-blue-600 opacity-0 group-hover:opacity-100 disabled:cursor-default disabled:opacity-0 dark:text-blue-300"
              >
                +
              </button>
              <div className="min-w-0 flex-1 pr-2">{children(i)}</div>
            </div>
            {i === hi && range && (
              <div className="my-1.5 ml-5 mr-2 rounded-md border bg-gray-25 px-3 py-2 font-sans dark:bg-white/[0.03]">
                {selection ? (
                  <>
                    <p className="mb-1.5 text-meta text-muted-foreground">{where(selection.anchor)} · shift-click another line to extend</p>
                    <Editor
                      label="Your comment on these lines"
                      text={draft}
                      onText={setDraft}
                      onSave={async (body) => {
                        await change({ op: "draft", d: { doc_id: doc.id, anchor: selection.anchor, quote: selection.quote, body } });
                        clear();
                      }}
                      onCancel={clear}
                    />
                  </>
                ) : (
                  <p className="text-meta text-muted-foreground">
                    A comment covers lines in one hunk of one file.{" "}
                    <button type="button" className="text-blue-600 hover:underline dark:text-blue-300" onClick={clear}>
                      Clear
                    </button>
                  </p>
                )}
              </div>
            )}
            {placed.get(i)?.map((t) => (
              <div key={t.id} className="ml-5 mr-2">
                <Thread thread={t} change={change} />
              </div>
            ))}
          </div>
        ))}
      </div>
    </>
  );
}

function placeOn(doc: Doc | undefined, a: Anchor): string {
  const on = doc && doc.round > 0 ? `round ${doc.round} diff` : "an earlier diff";
  return `${where(a)}, on the ${on}`;
}

function where(a: Anchor): string {
  const lines = a.from === a.to ? `line ${a.from}` : `lines ${a.from}–${a.to}`;
  if (!a.file) return lines;
  return `${a.file}, ${a.side === "old" ? "old" : "new"} ${lines}`;
}
