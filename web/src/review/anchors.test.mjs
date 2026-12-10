// Run with `npm test`, which compiles anchors.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { blockFor, blockSelection, diffRowFor, diffSelection, gitPath, parseDiff, quoteLimit } from "../../.test-out/review/anchors.js";
import { splitBlocks } from "../../.test-out/review/markdown.js";

const diff = `diff --git a/fx.go b/fx.go
index 1..2 100644
--- a/fx.go
+++ b/fx.go
@@ -10,4 +10,5 @@ func quote() {
 a := 1
-b := 2
--- c
+b := 3
+c := 4
 d := 5
diff --git a/new.md b/new.md
new file mode 100644
--- /dev/null
+++ b/new.md
@@ -0,0 +1 @@
+hello`;

test("rows carry their file and line numbers", () => {
  const rows = parseDiff(diff);
  const lines = rows.map((r) => [r.kind, r.file, r.old ?? null, r.new ?? null]);
  assert.deepEqual(lines.slice(4, 11), [
    ["hunk", "fx.go", null, null],
    ["context", "fx.go", 10, 10],
    ["del", "fx.go", 11, null],
    ["del", "fx.go", 12, null],
    ["add", "fx.go", null, 11],
    ["add", "fx.go", null, 12],
    ["context", "fx.go", 13, 13],
  ]);
  assert.deepEqual(lines.at(-1), ["add", "new.md", null, 1]);
});

test("a selection takes the first row's side", () => {
  const rows = parseDiff(diff);
  assert.deepEqual(diffSelection(rows, 8, 9), { anchor: { file: "fx.go", side: "new", from: 11, to: 12 }, quote: "+b := 3\n+c := 4" });
  assert.deepEqual(diffSelection(rows, 6, 8).anchor, { file: "fx.go", side: "old", from: 11, to: 12 });
  assert.deepEqual(diffSelection(rows, 9, 5).anchor, { file: "fx.go", side: "new", from: 10, to: 12 });
});

test("a selection stays in one file and on lines", () => {
  const rows = parseDiff(diff);
  assert.equal(diffSelection(rows, 4, 6), null);
  assert.equal(diffSelection(rows, 10, rows.length - 1), null);
});

test("a thread shows under its last line", () => {
  const rows = parseDiff(diff);
  assert.equal(diffRowFor(rows, { file: "fx.go", side: "new", from: 11, to: 12 }), 9);
  assert.equal(diffRowFor(rows, { file: "fx.go", side: "old", from: 11, to: 11 }), 6);
  assert.equal(diffRowFor(rows, { file: "gone.go", side: "new", from: 1, to: 1 }), -1);
});

test("doc selections span whole blocks and quote their lines", () => {
  const src = "# T\n\nOne\ntwo\n\n- a\n- b";
  const blocks = splitBlocks(src);
  const lines = src.split("\n");
  assert.deepEqual(blockSelection(blocks, lines, 2, 1), { anchor: { from: 3, to: 6 }, quote: "One\ntwo\n\n- a" });
  assert.equal(blockFor(blocks, { from: 3, to: 4 }), 1);
  assert.equal(blockFor(blocks, { from: 1, to: 99 }), -1);
});

test("a quoted path is decoded, from the +++ line or the old side for a deleted file", () => {
  const diff = [
    'diff --git "a/caf\\303\\251 \\"x\\".txt" "b/caf\\303\\251 \\"x\\".txt"',
    "index 1..2 100644",
    '--- "a/caf\\303\\251 \\"x\\".txt"',
    '+++ "b/caf\\303\\251 \\"x\\".txt"',
    "@@ -1 +1 @@",
    "-old",
    "+new",
    "diff --git a/my file.go b/my file.go",
    "deleted file mode 100644",
    "--- a/my file.go",
    "+++ /dev/null",
    "@@ -1 +0,0 @@",
    "-gone",
  ].join("\n");
  const rows = parseDiff(diff);
  assert.equal(rows[0].file, 'café "x".txt');
  assert.deepEqual(diffSelection(rows, 6, 6).anchor, { file: 'café "x".txt', side: "new", from: 1, to: 1 });
  assert.deepEqual(diffSelection(rows, 12, 12).anchor, { file: "my file.go", side: "old", from: 1, to: 1 });
  assert.equal(gitPath('"a\\tb" rest').path, "a\tb");
  assert.equal(gitPath('"a\\tb" rest').rest, "rest");
});

test("a quote stays within the daemon's limit, and the anchor keeps every line", () => {
  const text = "```\n" + "é".repeat(quoteLimit + 50) + "\n```";
  const blocks = splitBlocks(text);
  const s = blockSelection(blocks, text.split("\n"), 0, 0);
  assert.equal(Array.from(s.quote).length, quoteLimit);
  assert.ok(s.quote.endsWith("…"));
  assert.deepEqual(s.anchor, { from: 1, to: 3 });
});
