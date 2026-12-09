// Agent-written text is shown as text, never as markup. These helpers make
// the characters that could mislead visible: anything outside printable ASCII
// in an argument, and terminal control sequences in a command's output.

export interface Segment {
  text: string;
  // Set on a character outside printable ASCII: its code point, such as U+201C.
  codePoint?: string;
  // Set when the character shows nothing by itself (a space other than the
  // ASCII one, a control or format character), so its code point is shown.
  invisible?: boolean;
}

export function codePoint(ch: string): string {
  return `U+${ch.codePointAt(0)!.toString(16).toUpperCase().padStart(4, "0")}`;
}

function isPrintableASCII(ch: string): boolean {
  const c = ch.codePointAt(0)!;
  return c >= 0x20 && c <= 0x7e;
}

const invisible = /^[\p{C}\p{Z}]$/u;

export function segments(text: string): Segment[] {
  const out: Segment[] = [];
  let plain = "";
  for (const ch of text) {
    if (isPrintableASCII(ch)) {
      plain += ch;
      continue;
    }
    if (plain) out.push({ text: plain });
    plain = "";
    out.push({ text: ch, codePoint: codePoint(ch), invisible: invisible.test(ch) });
  }
  if (plain) out.push({ text: plain });
  return out;
}

// unusual lists each distinct character outside printable ASCII, in order.
export function unusual(texts: string[]): string[] {
  const seen = new Set<string>();
  for (const t of texts) {
    for (const ch of t) if (!isPrintableASCII(ch)) seen.add(ch);
  }
  return [...seen].map((ch) => (invisible.test(ch) ? codePoint(ch) : `${ch} ${codePoint(ch)}`));
}

// A CSI or OSC escape sequence, or a lone escape and the character after it.
const escapes = /\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-Z\\-_])?/g;
const controls = /[\x00-\x08\x0b-\x1f\x7f-\x9f]/g;

// cleanOutput turns a command's output into plain text: escape sequences and
// control characters other than newline and tab are removed, and a carriage
// return starts a new line.
export function cleanOutput(text: string): string {
  return text.replace(/\r\n/g, "\n").replace(escapes, "").replace(/\r/g, "\n").replace(controls, "");
}
