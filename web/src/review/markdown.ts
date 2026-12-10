// A small markdown reader for the documents agents show Ben. It splits a
// document into blocks that keep their source lines, so a comment can name
// the lines it is about, and parses inline text into tokens the page renders
// as elements. Nothing here produces HTML: raw HTML in a document stays text.

export type Block =
  | { kind: "heading"; from: number; to: number; level: number; text: string }
  | { kind: "paragraph"; from: number; to: number; text: string }
  | { kind: "code"; from: number; to: number; lang: string; text: string }
  | { kind: "quote"; from: number; to: number; text: string }
  | { kind: "item"; from: number; to: number; ordered: boolean; marker: string; depth: number; text: string }
  | { kind: "rule"; from: number; to: number }
  | { kind: "table"; from: number; to: number; text: string };

const fence = /^ {0,3}(`{3,}|~{3,})\s*([\w+-]*)/;
const heading = /^ {0,3}(#{1,6})\s+(.*?)\s*#*\s*$/;
const rule = /^ {0,3}([-*_])(\s*\1){2,}\s*$/;
const item = /^(\s*)([-*+]|\d{1,9}[.)])\s+(.*)$/;
const quote = /^ {0,3}>\s?(.*)$/;
const tableRow = /^\s*\|.*\|\s*$/;

function blank(line: string): boolean {
  return line.trim() === "";
}

function startsBlock(line: string): boolean {
  return fence.test(line) || heading.test(line) || rule.test(line) || item.test(line) || quote.test(line) || tableRow.test(line);
}

// splitBlocks reads a document into blocks. Lines count from 1.
export function splitBlocks(src: string): Block[] {
  const lines = src.replace(/\r\n?/g, "\n").replace(/\n$/, "").split("\n");
  const blocks: Block[] = [];
  let i = 0;
  while (i < lines.length) {
    const line = lines[i];
    const from = i + 1;
    if (blank(line)) {
      i++;
      continue;
    }
    const f = fence.exec(line);
    if (f) {
      const close = new RegExp(`^ {0,3}${f[1][0]}{${f[1].length},}\\s*$`);
      const body: string[] = [];
      i++;
      while (i < lines.length && !close.test(lines[i])) body.push(lines[i++]);
      i = Math.min(i + 1, lines.length);
      blocks.push({ kind: "code", from, to: i, lang: f[2], text: body.join("\n") });
      continue;
    }
    const h = heading.exec(line);
    if (h) {
      blocks.push({ kind: "heading", from, to: from, level: h[1].length, text: h[2] });
      i++;
      continue;
    }
    if (rule.test(line)) {
      blocks.push({ kind: "rule", from, to: from });
      i++;
      continue;
    }
    const it = item.exec(line);
    if (it) {
      const indent = it[1].replace(/\t/g, "  ").length;
      const text = [it[3]];
      i++;
      // An item runs on over lines indented past its marker.
      while (i < lines.length && !blank(lines[i]) && !item.test(lines[i]) && /^\s+\S/.test(lines[i]) && !fence.test(lines[i])) {
        text.push(lines[i++].trim());
      }
      blocks.push({
        kind: "item",
        from,
        to: i,
        ordered: /\d/.test(it[2]),
        marker: it[2],
        depth: Math.min(Math.floor(indent / 2), 6),
        text: text.join(" "),
      });
      continue;
    }
    if (quote.test(line)) {
      const text: string[] = [];
      while (i < lines.length && quote.test(lines[i])) text.push(quote.exec(lines[i++])![1]);
      blocks.push({ kind: "quote", from, to: i, text: text.join("\n") });
      continue;
    }
    if (tableRow.test(line)) {
      const text: string[] = [];
      while (i < lines.length && tableRow.test(lines[i])) text.push(lines[i++]);
      blocks.push({ kind: "table", from, to: i, text: text.join("\n") });
      continue;
    }
    const text = [line];
    i++;
    while (i < lines.length && !blank(lines[i]) && !startsBlock(lines[i])) text.push(lines[i++]);
    blocks.push({ kind: "paragraph", from, to: i, text: text.join("\n") });
  }
  return blocks;
}

export type Inline =
  | { kind: "text"; text: string }
  | { kind: "code"; text: string }
  | { kind: "strong"; children: Inline[] }
  | { kind: "em"; children: Inline[] }
  | { kind: "link"; href: string; children: Inline[] }
  | { kind: "break" };

// safeHref keeps the links a document may open: web pages and mail. Anything
// else, such as javascript: or a relative path, is shown as text.
export function safeHref(href: string): string | null {
  const h = href.trim();
  return /^(https?:\/\/|mailto:)/i.test(h) ? h : null;
}

const inlineRules: { re: RegExp; make: (m: RegExpExecArray) => Inline }[] = [
  { re: /`([^`\n]+)`/, make: (m) => ({ kind: "code", text: m[1] }) },
  {
    re: /!?\[([^\]\n]+)\]\(([^)\s]+)(?:\s+"[^"]*")?\)/,
    make: (m) => {
      const href = safeHref(m[2]);
      return href ? { kind: "link", href, children: parseInline(m[1]) } : { kind: "text", text: m[0] };
    },
  },
  { re: /<(https?:\/\/[^>\s]+)>/, make: (m) => ({ kind: "link", href: m[1], children: [{ kind: "text", text: m[1] }] }) },
  { re: /\*\*(?=\S)([^*]+?)\*\*|(?<!\w)__(?=\S)([^_]+?)__(?!\w)/, make: (m) => ({ kind: "strong", children: parseInline(m[1] ?? m[2]) }) },
  { re: /\*(?=\S)([^*]+?)\*|(?<!\w)_(?=\S)([^_]+?)_(?!\w)/, make: (m) => ({ kind: "em", children: parseInline(m[1] ?? m[2]) }) },
  { re: /\bhttps?:\/\/[^\s<>()]+[^\s<>().,;:!?'"]/, make: (m) => ({ kind: "link", href: m[0], children: [{ kind: "text", text: m[0] }] }) },
  { re: / {2,}\n|\\\n/, make: () => ({ kind: "break" }) },
];

// parseInline reads the text of a block into tokens: the earliest match wins,
// and text between matches is kept as it is.
export function parseInline(text: string): Inline[] {
  const out: Inline[] = [];
  let rest = text;
  while (rest) {
    let best: { at: number; m: RegExpExecArray; make: (m: RegExpExecArray) => Inline } | null = null;
    for (const rule of inlineRules) {
      const m = rule.re.exec(rest);
      if (m && (!best || m.index < best.at)) best = { at: m.index, m, make: rule.make };
    }
    if (!best) {
      push(out, rest);
      break;
    }
    if (best.at > 0) push(out, rest.slice(0, best.at));
    out.push(best.make(best.m));
    rest = rest.slice(best.at + best.m[0].length);
  }
  return out;
}

function push(out: Inline[], text: string) {
  const last = out[out.length - 1];
  if (last?.kind === "text") last.text += text;
  else out.push({ kind: "text", text });
}
