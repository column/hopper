// githubMarkdown turns a GitHub comment into the markdown the page's reader
// renders: HTML comments are dropped, and the HTML GitHub renders (details,
// summary, links, bold, breaks) becomes markdown or is dropped for its text.
// Code spans and fenced blocks are kept as written. The daemon does the same
// when it reads a comment, but leaves HTML entities be; this covers notes
// stored before it did, and decodes the entities last, as text.

const fenceLine = /^ {0,3}(`{3,}|~{3,})/;
const codeOrComment = /(`[^`\n]*`)|<!--[\s\S]*?-->/g;
const summaryTag = /<summary[^>]*>([\s\S]*?)<\/summary>/gi;
const anchorTag = /<a\s[^>]*?href\s*=\s*["']([^"']+)["'][^>]*>([\s\S]*?)<\/a>/gi;
const strongTag = /<\/?(strong|b)>/gi;
const emTag = /<\/?(em|i)>/gi;
const codeTag = /<\/?code>/gi;
const breakTag = /<br\s*\/?>/gi;
const blockTag = /<\/?p>|<\/?div[^>]*>|<hr\s*\/?>/gi;
const blankLines = /\n[ \t]*\n(?:[ \t]*\n)+/g;
const htmlTag =
  /<\/?(a|abbr|blockquote|details|del|div|g-emoji|h[1-6]|img|ins|kbd|li|ol|p|picture|pre|relative-time|s|samp|source|span|sub|summary|sup|table|tbody|td|th|thead|tr|tt|u|ul)(\s[^<>]*)?\/?>/gi;
const entities: Record<string, string> = { "&amp;": "&", "&lt;": "<", "&gt;": ">", "&quot;": '"', "&#39;": "'", "&nbsp;": " " };

export function githubMarkdown(body: string): string {
  const out: string[] = [];
  let prose: string[] = [];
  const flush = () => {
    if (prose.length > 0) out.push(markdownProse(prose.join("\n")));
    prose = [];
  };
  // fence is the open fence's delimiter; a fence of the same character at
  // least as long closes it.
  let fence = "";
  for (const line of body.replace(/\r\n/g, "\n").split("\n")) {
    const m = fenceLine.exec(line);
    if (!fence && m) {
      flush();
      fence = m[1];
      out.push(line);
    } else if (fence) {
      if (m && m[1][0] === fence[0] && m[1].length >= fence.length && !line.slice(m[0].length).trim()) fence = "";
      out.push(line);
    } else {
      prose.push(line);
    }
  }
  flush();
  return out.join("\n").replace(/^\n+|\n+$/g, "");
}

function markdownProse(s: string): string {
  let out = "";
  let at = 0;
  for (const m of s.matchAll(codeOrComment)) {
    out += decode(markdownHTML(s.slice(at, m.index)));
    if (m[1] !== undefined) out += m[0];
    at = m.index + m[0].length;
  }
  return (out + decode(markdownHTML(s.slice(at)))).replace(blankLines, "\n\n");
}

function markdownHTML(s: string): string {
  return s
    .replace(summaryTag, (_, inner: string) => {
      let text = markdownHTML(inner).trim();
      if (!text) return "\n";
      if (!text.startsWith("**")) text = `**${text}**`;
      return `\n${text}\n\n`;
    })
    .replace(anchorTag, (_, href: string, inner: string) => `[${inner.replace(htmlTag, "").trim() || href}](${href})`)
    .replace(strongTag, "**")
    .replace(emTag, "*")
    .replace(codeTag, "`")
    .replace(breakTag, "  \n")
    .replace(blockTag, "\n\n")
    .replace(htmlTag, "");
}

// decode shows the HTML entities as the characters they stand for, which the
// page renders as text.
function decode(s: string): string {
  return s.replace(/&(amp|lt|gt|quot|#39|nbsp);/g, (e) => entities[e]);
}
