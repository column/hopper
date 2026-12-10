// Run with `npm test`, which compiles text.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { byteSize, cleanOutput, segments, unusual } from "../../.test-out/lib/text.js";

test("a curly quote in an argument is marked with its code point", () => {
  assert.deepEqual(segments("--name=“prod”"), [
    { text: "--name=" },
    { text: "“", codePoint: "U+201C", invisible: false },
    { text: "prod" },
    { text: "”", codePoint: "U+201D", invisible: false },
  ]);
});

test("invisible characters are marked as invisible", () => {
  assert.deepEqual(segments("a b​c\td"), [
    { text: "a" },
    { text: " ", codePoint: "U+00A0", invisible: true },
    { text: "b" },
    { text: "​", codePoint: "U+200B", invisible: true },
    { text: "c" },
    { text: "\t", codePoint: "U+0009", invisible: true },
    { text: "d" },
  ]);
  assert.deepEqual(segments("plain --flag=1"), [{ text: "plain --flag=1" }]);
});

test("unusual lists each distinct character once", () => {
  assert.deepEqual(unusual(["“x”", "“", "café​"]), ["“ U+201C", "” U+201D", "é U+00E9", "U+200B"]);
  assert.deepEqual(unusual(["get", "pods"]), []);
});

test("cleanOutput removes escape sequences and control characters", () => {
  assert.equal(cleanOutput("\x1b[31mred\x1b[0m\r\nnext\x07\x1b]0;title\x07 line\rover\x00"), "red\nnext line\nover");
  assert.equal(cleanOutput("tab\tkept\n"), "tab\tkept\n");
});

test("in multi-line text a newline or a tab is plain, and anything else is still marked", () => {
  assert.deepEqual(segments("for ns in a b; do\n\techo $ns\ndone\n", true), [{ text: "for ns in a b; do\n\techo $ns\ndone\n" }]);
  assert.deepEqual(segments("echo “x”\n", true), [
    { text: "echo " },
    { text: "“", codePoint: "U+201C", invisible: false },
    { text: "x" },
    { text: "”", codePoint: "U+201D", invisible: false },
    { text: "\n" },
  ]);
  assert.deepEqual(unusual(["get"], ["a\n\tb", "c\u00a0d"]), ["U+00A0"]);
});

test("byteSize reads as bytes under a kilobyte and kilobytes above", () => {
  assert.equal(byteSize(0), "0 B");
  assert.equal(byteSize(412), "412 B");
  assert.equal(byteSize(1229), "1.2 KB");
  assert.equal(byteSize(256 * 1024), "256 KB");
});
