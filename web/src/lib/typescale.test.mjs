import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import { test } from "node:test";
import { cn } from "../../.test-out/ui/lib/utils.js";

const sizes = [...readFileSync(new URL("../index.css", import.meta.url), "utf8").matchAll(/--text-([a-z]+):/g)].map((m) => m[1]);

test("index.css defines the type scale", () => {
  assert.deepEqual(sizes, ["mini", "meta", "note", "body", "heading", "page"]);
});

test("cn keeps each size beside a colour, and lets a later size win", () => {
  for (const s of sizes) {
    assert.equal(cn(`text-${s}`, "text-gray-700"), `text-${s} text-gray-700`);
    assert.equal(cn(`text-${s}`, "text-sm"), "text-sm");
  }
});

test("the page sizes text from the scale, never in pixels", () => {
  const src = new URL("../", import.meta.url);
  const offenders = [];
  for (const file of readdirSync(src, { recursive: true })) {
    if (!/\.tsx?$/.test(file) || file.startsWith("ui/")) continue;
    const text = readFileSync(new URL(file, src), "utf8");
    for (const m of text.matchAll(/text-\[\d+(\.\d+)?px\]/g)) offenders.push(`${file}: ${m[0]}`);
  }
  assert.deepEqual(offenders, [], "use text-mini, text-meta, text-note, text-body, text-heading or text-page");
});
