// Run with `npm test`, which compiles github.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { githubMarkdown } from "../../.test-out/review/github.js";

test("plain text is kept", () => {
  assert.equal(githubMarkdown("Can this reuse the cursor?"), "Can this reuse the cursor?");
});

test("Linear's linkback becomes a bold link and its text", () => {
  const body =
    '<!-- linear-linkback -->\n<details>\n<summary><a href="https://linear.app/i/ENG-1">ENG-1 Do it</a></summary>\n<p>\n\n' +
    'The ticket &amp; more.\n</p>\n</details>\n<!-- linear-review-link -->\n<p><a href="https://linear.app/r">Review in Linear</a></p>\n';
  assert.equal(githubMarkdown(body), "**[ENG-1 Do it](https://linear.app/i/ENG-1)**\n\nThe ticket & more.\n\n[Review in Linear](https://linear.app/r)");
});

test("Codex's summary state comment is dropped and its summary is bold", () => {
  const body =
    '<!-- codex-pull-request-review-summary -->\n<!-- codex-review-state:v1 {"code_review":{"has_any_findings":false}} -->\n\n' +
    '<details>\n<summary><strong>Codex Review Summary</strong>: ✅ Completed</summary>\n\nSee <code>x</code> at <relative-time datetime="t">noon</relative-time><br/>next';
  assert.equal(githubMarkdown(body), "**Codex Review Summary**: ✅ Completed\n\nSee `x` at noon  \nnext");
});

test("code keeps its markup", () => {
  const body = "Keep `<!-- linear-linkback -->` here:\n```html\n<!-- keep -->\n<details><summary>x</summary></details>\n```\n<sub>small</sub> Vec<T>";
  assert.equal(githubMarkdown(body), "Keep `<!-- linear-linkback -->` here:\n```html\n<!-- keep -->\n<details><summary>x</summary></details>\n```\nsmall Vec<T>");
});

test("a longer fence holds a shorter one, and code keeps its blank lines", () => {
  const body = "````md\n```\n<details>keep</details>\n```\n\n\n\nstill code\n````\n<b>bold</b>";
  assert.equal(githubMarkdown(body), "````md\n```\n<details>keep</details>\n```\n\n\n\nstill code\n````\n**bold**");
});

test("a note the daemon converted converts again to the same text, entities shown", () => {
  assert.equal(githubMarkdown("Use &lt;details&gt; here  \nthen\n\n\n\nmore"), "Use <details> here  \nthen\n\nmore");
});
