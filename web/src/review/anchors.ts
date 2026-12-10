// Where a comment sits: lines of a markdown doc, or lines of one side of a
// file in a diff. The page selects rows; these turn a selection into the
// anchor the daemon stores, and an anchor back into the row a thread shows
// under.
import type { Block } from "./markdown";

export interface Anchor {
  file?: string;
  side?: "old" | "new";
  from?: number;
  to?: number;
}

export interface Selection {
  anchor: Anchor;
  quote: string;
}

export type RowKind = "file" | "hunk" | "add" | "del" | "meta" | "context";

// DiffRow is one line of `git diff` output with the file it belongs to and its
// line numbers in the old and new file, where it has them.
export interface DiffRow {
  kind: RowKind;
  text: string;
  file: string;
  old?: number;
  new?: number;
}

const hunkHeader = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/;

// The daemon refuses a longer quote; the anchor still names every line.
export const quoteLimit = 4000;

function bounded(quote: string): string {
  const chars = Array.from(quote);
  return chars.length <= quoteLimit ? quote : chars.slice(0, quoteLimit - 1).join("") + "…";
}

const escapes: Record<string, number> = { a: 7, b: 8, t: 9, n: 10, v: 11, f: 12, r: 13, '"': 34, "\\": 92 };

// gitPath reads a path as git writes it: bare, or in quotes with C escapes
// and octal bytes when it holds anything unusual. It returns the path and
// what follows it.
export function gitPath(s: string): { path: string; rest: string } {
  if (!s.startsWith('"')) {
    const sp = s.indexOf(" ");
    return sp < 0 ? { path: s, rest: "" } : { path: s.slice(0, sp), rest: s.slice(sp + 1) };
  }
  const bytes: number[] = [];
  let i = 1;
  for (; i < s.length && s[i] !== '"'; i++) {
    if (s[i] !== "\\") {
      bytes.push(...new TextEncoder().encode(s[i]));
      continue;
    }
    const oct = /^[0-7]{3}/.exec(s.slice(i + 1));
    if (oct) {
      bytes.push(parseInt(oct[0], 8));
      i += 3;
    } else {
      i++;
      bytes.push(escapes[s[i]] ?? s.charCodeAt(i));
    }
  }
  return { path: new TextDecoder().decode(new Uint8Array(bytes)), rest: s.slice(i + 2) };
}

function stripSide(path: string): string {
  return path.replace(/^[ab]\//, "");
}

// fileOf names a file from its `diff --git a/x b/y` line: the new path. For
// bare paths with spaces the split is a guess; the ---/+++ lines settle it.
function fileOf(line: string): string {
  const rest = line.slice("diff --git ".length);
  if (rest.startsWith('"')) return stripSide(gitPath(gitPath(rest).rest).path);
  const m = /^a\/(.*) b\/(.*)$/.exec(rest);
  return m ? m[2] : rest;
}

// headerPath reads the path of a `--- ` or `+++ ` line, without its a/ or b/
// and anything git put after a tab; /dev/null stays as it is.
function headerPath(line: string): string {
  const raw = line.slice(4);
  const path = raw.startsWith('"') ? gitPath(raw).path : raw.split("\t")[0];
  return path === "/dev/null" ? path : stripSide(path);
}

// parseDiff reads `git diff` output. Inside a hunk a line is classed by its
// first character alone, so a removed line that reads "--- x" stays removed.
export function parseDiff(text: string): DiffRow[] {
  const rows: DiffRow[] = [];
  let file = "";
  let oldFile = "";
  let oldLine = 0;
  let newLine = 0;
  let inHunk = false;
  for (const line of text.replace(/\n$/, "").split("\n")) {
    if (line.startsWith("diff --git ")) {
      file = fileOf(line);
      inHunk = false;
      rows.push({ kind: "file", text: line, file });
      continue;
    }
    const h = hunkHeader.exec(line);
    if (h) {
      oldLine = Number(h[1]);
      newLine = Number(h[2]);
      inHunk = true;
      rows.push({ kind: "hunk", text: line, file });
      continue;
    }
    if (!inHunk) {
      if (line.startsWith("--- ")) oldFile = headerPath(line);
      if (line.startsWith("+++ ")) {
        const p = headerPath(line);
        file = p === "/dev/null" ? oldFile : p;
      }
      rows.push({ kind: "meta", text: line, file });
      continue;
    }
    switch (line[0]) {
      case "+":
        rows.push({ kind: "add", text: line, file, new: newLine++ });
        break;
      case "-":
        rows.push({ kind: "del", text: line, file, old: oldLine++ });
        break;
      case " ":
      case undefined:
        rows.push({ kind: "context", text: line, file, old: oldLine++, new: newLine++ });
        break;
      default:
        rows.push({ kind: "meta", text: line, file });
    }
  }
  return rows;
}

// commentable is whether a comment can start on the row: a line of a file.
export function commentable(row: DiffRow): boolean {
  return row.old !== undefined || row.new !== undefined;
}

// diffSelection is the anchor for rows start..end (either order) of one file.
// The side is the first row's: a removed line is on the old side, anything
// else on the new. Rows without a line on that side add to the quote only.
export function diffSelection(rows: DiffRow[], start: number, end: number): Selection | null {
  const first = rows[start];
  if (!first || !commentable(first)) return null;
  const [lo, hi] = start <= end ? [start, end] : [end, start];
  const picked = rows.slice(lo, hi + 1);
  if (picked.some((r) => r.file !== first.file || !commentable(r))) return null;
  const side = first.kind === "del" ? "old" : "new";
  const numbers = picked.map((r) => r[side]).filter((n): n is number => n !== undefined);
  return {
    anchor: { file: first.file, side, from: Math.min(...numbers), to: Math.max(...numbers) },
    quote: bounded(picked.map((r) => r.text).join("\n")),
  };
}

// diffRowFor is the row a thread on anchor shows under: its last line, or -1
// if the diff has no such line.
export function diffRowFor(rows: DiffRow[], a: Anchor): number {
  if (!a.file || !a.side || a.to === undefined) return -1;
  const side = a.side;
  return rows.findIndex((r) => r.file === a.file && r[side] === a.to);
}

// blockSelection is the anchor for blocks start..end (either order) of a
// markdown doc, quoting their source lines.
export function blockSelection(blocks: Block[], lines: string[], start: number, end: number): Selection | null {
  const [lo, hi] = start <= end ? [start, end] : [end, start];
  if (!blocks[lo] || !blocks[hi]) return null;
  const from = blocks[lo].from;
  const to = blocks[hi].to;
  return { anchor: { from, to }, quote: bounded(lines.slice(from - 1, to).join("\n")) };
}

// blockFor is the block a thread on anchor shows under: the one holding its
// last line, or -1.
export function blockFor(blocks: Block[], a: Anchor): number {
  if (a.to === undefined) return -1;
  const to = a.to;
  return blocks.findIndex((b) => b.from <= to && to <= b.to);
}
