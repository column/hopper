// Run with `npm test`, which compiles settings.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { arrange, groupSettings, shown, toggled, typed } from "../../../.test-out/components/settings/settings.js";

const s = (path, group, extra = {}) => ({ path, group, label: path.join("."), kind: "text", live: true, value: "", ...extra });

test("groups keep the daemon's order", () => {
  const groups = groupSettings([s(["a"], "Agents"), s(["b"], "Review"), s(["c"], "Agents")]);
  assert.deepEqual(groups.map((g) => [g.group, g.settings.map((x) => x.path[0])]), [["Agents", ["a", "c"]], ["Review", ["b"]]]);
});

test("a list reads and writes as comma-separated text", () => {
  const list = s(["linear", "agent_states"], "Linear", { kind: "list" });
  assert.equal(shown(["In Progress", "Validation"]), "In Progress, Validation");
  assert.deepEqual(typed(list, " In Progress, , Done "), ["In Progress", "Done"]);
});

test("an int is a number only when it is a whole one", () => {
  const n = s(["concurrency"], "Queue", { kind: "int" });
  assert.equal(typed(n, " 7 "), 7);
  assert.equal(typed(n, "7.5"), "7.5");
});

test("toggling a choice keeps the options' order", () => {
  const spare = s(["spare", "repos"], "Queue", { kind: "choices", options: ["column", "hopper", "tape"], value: ["hopper"] });
  assert.deepEqual(toggled(spare, "column"), ["column", "hopper"]);
  assert.deepEqual(toggled(spare, "hopper"), []);
});

test("arrange puts the basic settings first, a row per repo, and the rest under Advanced", () => {
  const got = arrange([
    s(["concurrency"], "Queue", { basic: true }),
    s(["worktrees_dir"], "Queue"),
    s(["repos", "column", "reviewers"], "Repo column", { basic: true }),
    s(["repos", "column", "vendor"], "Repo column"),
    s(["repos", "column", "land"], "Repo column", { basic: true }),
    s(["repos", "hopper", "land"], "Repo hopper", { basic: true }),
    s(["github", "poll"], "GitHub"),
  ]);
  assert.deepEqual(got.basic.map((g) => [g.group, g.settings.map((x) => x.path.join("."))]), [["Queue", ["concurrency"]]]);
  assert.deepEqual(got.repos.map((r) => [r.repo, r.settings.map((x) => x.path[2])]), [["column", ["reviewers", "land"]], ["hopper", ["land"]]]);
  assert.deepEqual(got.advanced.map((g) => g.group), ["Queue", "Repo column", "GitHub"]);
});
