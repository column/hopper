import assert from "node:assert/strict";
import { test } from "node:test";
import { imagesIn, typedPaths } from "../../../.test-out/components/terminal/images.js";

const item = (kind, type, file = { name: type }) => ({ kind, type, getAsFile: () => file });

test("only image files are taken from a drop or paste", () => {
  const got = imagesIn([item("string", "text/plain"), item("file", "image/png"), item("file", "application/pdf"), item("file", "image/jpeg", null)]);
  assert.deepEqual(got, [{ name: "image/png" }]);
});

test("paths are typed as a terminal types dropped files", () => {
  assert.equal(typedPaths(["/a/b.png"]), "/a/b.png ");
  assert.equal(typedPaths(["/a b/c.png", "/d.png"]), "/a\\ b/c.png /d.png ");
});
