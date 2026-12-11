import type { ReactNode } from "react";
import { cn } from "@/lib/utils";
import { type Block, cells, type Inline, parseInline, splitBlocks, type Tone } from "./markdown";

const link = "text-blue-600 underline-offset-2 hover:underline dark:text-blue-300";

function inlines(tokens: Inline[]): ReactNode[] {
  return tokens.map((t, i) => {
    switch (t.kind) {
      case "text":
        return t.text;
      case "code":
        return (
          <code key={i} className="rounded bg-gray-100 px-1 py-px font-mono text-[0.92em] dark:bg-white/10">
            {t.text}
          </code>
        );
      case "strong":
        return <strong key={i}>{inlines(t.children)}</strong>;
      case "em":
        return <em key={i}>{inlines(t.children)}</em>;
      case "link":
        return (
          <a key={i} className={link} href={t.href} target="_blank" rel="noreferrer noopener">
            {inlines(t.children)}
          </a>
        );
      case "break":
        return <br key={i} />;
    }
  });
}

export function Text({ text }: { text: string }) {
  return <>{inlines(parseInline(text))}</>;
}

const headingSize = ["text-page", "text-heading", "text-body", "text-body", "text-note", "text-note"];

function Table({ text }: { text: string }) {
  const rows = text.split("\n");
  const head = cells(rows[0]);
  const divider = rows[1] && /^[\s|:-]+$/.test(rows[1]);
  const body = rows.slice(divider ? 2 : 1).map(cells);
  return (
    <table className="my-1 text-note">
      <thead>
        <tr>
          {head.map((c, i) => (
            <th key={i} className="border px-2 py-1 text-left font-medium">
              <Text text={c} />
            </th>
          ))}
        </tr>
      </thead>
      <tbody>
        {body.map((r, i) => (
          <tr key={i}>
            {r.map((c, j) => (
              <td key={j} className="border px-2 py-1 align-top">
                <Text text={c} />
              </td>
            ))}
          </tr>
        ))}
      </tbody>
    </table>
  );
}

// Row is one row of a doc's table, on its own so it can be commented on; the
// rows of a table share its columns, so they line up as one table.
function Row({ block }: { block: Extract<Block, { kind: "row" }> }) {
  return (
    <div className={cn("grid border-y border-l text-note", block.head && "font-medium")} style={{ gridTemplateColumns: block.columns }}>
      {block.cells.map((c, i) => (
        <div key={i} className="min-w-0 border-r px-2 py-1 [overflow-wrap:anywhere]">
          <Text text={c} />
        </div>
      ))}
    </div>
  );
}

const toneStyle: Record<Tone, { label: string; box: string; title: string }> = {
  note: { label: "Note", box: "border-blue-500 bg-blue-500/8 dark:bg-blue-500/12", title: "text-blue-700 dark:text-blue-300" },
  tip: { label: "Tip", box: "border-seafoam-500 bg-seafoam-500/8 dark:bg-seafoam-500/12", title: "text-seafoam-800 dark:text-seafoam-300" },
  important: { label: "Important", box: "border-purple-500 bg-purple-500/8 dark:bg-purple-500/12", title: "text-purple-700 dark:text-purple-300" },
  warning: { label: "Warning", box: "border-yellow-500 bg-yellow-500/10 dark:bg-yellow-500/12", title: "text-yellow-800 dark:text-yellow-300" },
  caution: { label: "Caution", box: "border-red-500 bg-red-500/8 dark:bg-red-500/12", title: "text-red-700 dark:text-red-300" },
};

function CalloutLabel({ tone }: { tone: Tone }) {
  return <p className={cn("text-note font-medium", toneStyle[tone].title)}>{toneStyle[tone].label}</p>;
}

// Callout is a GitHub alert (> [!NOTE] and the like): a tinted box whose body
// is markdown of its own.
function Callout({ block }: { block: Extract<Block, { kind: "callout" }> }) {
  return (
    <div className={cn("rounded-r border-l-4 px-3 py-2 [overflow-wrap:anywhere]", toneStyle[block.tone].box)}>
      <CalloutLabel tone={block.tone} />
      <div className="mt-1 grid gap-1">
        {splitBlocks(block.text).map((b) => (
          <BlockView key={b.from} block={b} />
        ))}
      </div>
    </div>
  );
}

// Part is one line or block of a doc's callout, on its own so it can be
// commented on; the parts of a callout join into one box.
function Part({ block }: { block: Extract<Block, { kind: "part" }> }) {
  return (
    <div
      className={cn(
        "border-l-4 px-3 py-0.5 [overflow-wrap:anywhere]",
        toneStyle[block.tone].box,
        block.first && "rounded-tr pt-2",
        block.last && "rounded-br pb-2",
      )}
    >
      {block.inner ? <BlockView block={block.inner} /> : <CalloutLabel tone={block.tone} />}
    </div>
  );
}

// Markdown renders a short markdown text, such as a brief's bullets on a card,
// as blocks.
export function Markdown({ text, className }: { text: string; className?: string }) {
  return (
    <div className={cn("grid gap-1 [overflow-wrap:anywhere]", className)}>
      {splitBlocks(text).map((b) => (
        <BlockView key={b.from} block={b} />
      ))}
    </div>
  );
}

// BlockView renders one markdown block as elements; no HTML from the
// document reaches the page.
export function BlockView({ block }: { block: Block }) {
  switch (block.kind) {
    case "heading":
      return (
        <p className={cn("font-medium text-blue-800 dark:text-white", headingSize[block.level - 1], block.level <= 2 && "mt-2")}>
          <Text text={block.text} />
        </p>
      );
    case "paragraph":
      return (
        <p className="[overflow-wrap:anywhere]">
          <Text text={block.text} />
        </p>
      );
    case "code":
      return <pre className="overflow-x-auto rounded border bg-gray-25 px-2 py-1.5 font-mono text-meta leading-snug dark:bg-white/[0.03]">{block.text}</pre>;
    case "quote":
      return (
        <blockquote className="border-l-2 pl-3 text-muted-foreground [overflow-wrap:anywhere]">
          <Text text={block.text} />
        </blockquote>
      );
    case "callout":
      return <Callout block={block} />;
    case "part":
      return <Part block={block} />;
    case "item":
      return (
        <div className="flex gap-2 [overflow-wrap:anywhere]" style={{ paddingLeft: `${block.depth * 1.25}rem` }}>
          <span className="shrink-0 text-muted-foreground tabular-nums">{block.ordered ? block.marker : "•"}</span>
          <span className="min-w-0">
            <Text text={block.text} />
          </span>
        </div>
      );
    case "rule":
      return <hr className="my-1" />;
    case "table":
      return <Table text={block.text} />;
    case "row":
      return <Row block={block} />;
  }
}
