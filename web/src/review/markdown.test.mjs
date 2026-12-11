// Run with `npm test`, which compiles markdown.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { calloutParts, parseInline, safeHref, sameCallout, sameTable, splitBlocks, tableRows } from "../../.test-out/review/markdown.js";

const doc = `# Plan

Two vendors ignore rate_date.
We pass it through.

- First step
  runs on
- Second step
1. Numbered

\`\`\`go
x := 1

y := 2
\`\`\`

> A quote
> over two lines

---
| a | b |
| - | - |
<script>alert(1)</script>`;

test("blocks keep their source lines", () => {
  const blocks = splitBlocks(doc);
  assert.deepEqual(
    blocks.map((b) => [b.kind, b.from, b.to]),
    [
      ["heading", 1, 1],
      ["paragraph", 3, 4],
      ["item", 6, 7],
      ["item", 8, 8],
      ["item", 9, 9],
      ["code", 11, 15],
      ["quote", 17, 18],
      ["rule", 20, 20],
      ["table", 21, 22],
      ["paragraph", 23, 23],
    ],
  );
  assert.equal(blocks[2].text, "First step runs on");
  assert.equal(blocks[4].ordered, true);
  assert.equal(blocks[5].text, "x := 1\n\ny := 2");
  assert.equal(blocks[5].lang, "go");
  assert.equal(blocks[6].text, "A quote\nover two lines");
});

test("raw HTML stays text", () => {
  const last = splitBlocks(doc).at(-1);
  assert.deepEqual(parseInline(last.text), [{ kind: "text", text: "<script>alert(1)</script>" }]);
});

test("an unclosed fence runs to the end", () => {
  assert.deepEqual(splitBlocks("```\na\nb").map((b) => [b.kind, b.from, b.to, b.text]), [["code", 1, 3, "a\nb"]]);
});

test("inline code, emphasis and links", () => {
  assert.deepEqual(parseInline("Run `make test` **now**, see [the doc](https://x.dev/a) or _this_."), [
    { kind: "text", text: "Run " },
    { kind: "code", text: "make test" },
    { kind: "text", text: " " },
    { kind: "strong", children: [{ kind: "text", text: "now" }] },
    { kind: "text", text: ", see " },
    { kind: "link", href: "https://x.dev/a", children: [{ kind: "text", text: "the doc" }] },
    { kind: "text", text: " or " },
    { kind: "em", children: [{ kind: "text", text: "this" }] },
    { kind: "text", text: "." },
  ]);
});

test("snake_case is not emphasis, and code keeps its stars", () => {
  assert.deepEqual(parseInline("rate_date and `a*b*c`"), [
    { kind: "text", text: "rate_date and " },
    { kind: "code", text: "a*b*c" },
  ]);
});

test("only web and mail links open", () => {
  assert.equal(safeHref("javascript:alert(1)"), null);
  assert.equal(safeHref("/api/view"), null);
  assert.equal(safeHref("mailto:ben@example.com"), "mailto:ben@example.com");
  assert.deepEqual(parseInline("[x](javascript:alert(1))"), [{ kind: "text", text: "[x](javascript:alert(1))" }]);
});

test("a bare URL is a link without its trailing period", () => {
  assert.deepEqual(parseInline("See https://linear.app/x."), [
    { kind: "text", text: "See " },
    { kind: "link", href: "https://linear.app/x", children: [{ kind: "text", text: "https://linear.app/x" }] },
    { kind: "text", text: "." },
  ]);
});

test("a table splits into rows that share its columns", () => {
  const src = "Intro\n\n| Where | Verdict |\n|---|---|\n| daemon | fine |\n| agents | most of the cost, by far |\n\nAfter";
  const blocks = tableRows(splitBlocks(src));
  assert.deepEqual(
    blocks.map((b) => [b.kind, b.from, b.to]),
    [
      ["paragraph", 1, 1],
      ["row", 3, 4],
      ["row", 5, 5],
      ["row", 6, 6],
      ["paragraph", 8, 8],
    ],
  );
  const [, head, first, last] = blocks;
  assert.equal(head.head, true);
  assert.deepEqual(first.cells, ["daemon", "fine"]);
  assert.equal(head.columns, last.columns);
  assert.equal(head.columns, "minmax(3rem, 6fr) minmax(3rem, 24fr)");
  assert.deepEqual([sameTable(blocks[0], head), sameTable(head, first), sameTable(first, last), sameTable(last, blocks[4])], [false, true, true, false]);
});

test("a table without a divider has no header, and short rows are padded", () => {
  const [a, b] = tableRows(splitBlocks("| a | b |\n| c |"));
  assert.deepEqual([a.head, a.from, a.to, b.cells], [false, 1, 1, ["c", ""]]);
});

test("two tables back to back stay apart", () => {
  const blocks = tableRows(splitBlocks("| a |\n|---|\n| b |\n\n| c |\n|---|\n| d |"));
  assert.deepEqual(blocks.map((b) => b.last), [false, true, false, true]);
  assert.equal(sameTable(blocks[1], blocks[2]), false);
});

test("a quote led by an alert marker is a callout of that tone", () => {
  for (const tone of ["note", "tip", "important", "warning", "caution"]) {
    const [b] = splitBlocks(`> [!${tone.toUpperCase()}]\n> Body`);
    assert.deepEqual(b, { kind: "callout", from: 1, to: 2, tone, text: "Body" });
  }
});

test("alert markers ignore case", () => {
  assert.deepEqual(
    ["[!warning]", "[!Warning]", " [!WARNING] "].map((m) => splitBlocks(`> ${m}\n> Careful`)[0].tone),
    ["warning", "warning", "warning"],
  );
});

test("other quotes stay quotes", () => {
  for (const src of ["> Just a quote", "> [!NOTE] inline text", "> [!UNKNOWN]\n> x", "> text\n> [!NOTE]"]) {
    assert.equal(splitBlocks(src)[0].kind, "quote", src);
  }
});

test("a callout keeps its source lines", () => {
  const src = "Intro\n\n> [!IMPORTANT]\n> **Needs your eyes**\n> - one\n> - two\n\n> plain\n\nAfter";
  assert.deepEqual(
    splitBlocks(src).map((b) => [b.kind, b.from, b.to]),
    [
      ["paragraph", 1, 1],
      ["callout", 3, 6],
      ["quote", 8, 8],
      ["paragraph", 10, 10],
    ],
  );
});

test("a callout's body reads as blocks", () => {
  const [b] = splitBlocks("> [!IMPORTANT]\n> **Needs your eyes**\n> - **1 `sqli-body-count`:** changes paths.\n> - **2 `block-validated`:** blocks.");
  assert.equal(b.text, "**Needs your eyes**\n- **1 `sqli-body-count`:** changes paths.\n- **2 `block-validated`:** blocks.");
  const inner = splitBlocks(b.text);
  assert.deepEqual(
    inner.map((x) => x.kind),
    ["paragraph", "item", "item"],
  );
  assert.equal(inner[1].text, "**1 `sqli-body-count`:** changes paths.");
  assert.deepEqual(parseInline(inner[1].text)[0].kind, "strong");
});

test("a callout splits into parts on its source lines, one per body block", () => {
  const src = "Intro\n\n> [!IMPORTANT]\n> **Needs your eyes**\n> - one\n>   runs on\n> - two\n\n> plain";
  const blocks = calloutParts(splitBlocks(src));
  assert.deepEqual(
    blocks.map((b) => [b.kind, b.from, b.to, b.inner?.kind ?? null, b.inner?.from ?? null, b.first ?? null, b.last ?? null]),
    [
      ["paragraph", 1, 1, null, null, null, null],
      ["part", 3, 3, null, null, true, false],
      ["part", 4, 4, "paragraph", 4, false, false],
      ["part", 5, 6, "item", 5, false, false],
      ["part", 7, 7, "item", 7, false, true],
      ["quote", 9, 9, null, null, null, null],
    ],
  );
  assert.ok(blocks.every((b) => b.kind !== "part" || b.tone === "important"));
  assert.deepEqual(
    blocks.slice(0, -1).map((b, i) => sameCallout(b, blocks[i + 1])),
    [false, true, true, true, false],
  );
  assert.deepEqual(calloutParts(splitBlocks("> [!NOTE]")).map((b) => [b.from, b.first, b.last]), [[1, true, true]]);
});
