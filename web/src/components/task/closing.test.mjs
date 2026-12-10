import assert from "node:assert/strict";
import { test } from "node:test";
import { closeAsk, closeBlocked, closeChoices, closeDoes, unpushedWarning } from "../../../.test-out/components/task/closing.js";

test("what closing by hand does", () => {
  assert.equal(
    closeDoes("ENG-2", "Validation", true),
    "Stop the sessions, cancel its open cards, remove the worktree and local branch and move ENG-2 to Validation unless it is done",
  );
  assert.equal(closeDoes(undefined, "Validation", false), "Stop the sessions and cancel its open cards");
  assert.equal(closeDoes("ENG-2", undefined, false), "Stop the sessions and cancel its open cards");
});

test("unpushed work is named, and nothing is said without it", () => {
  assert.equal(
    unpushedWarning("2 uncommitted changes and 1 commit on eng-2-x not on any remote"),
    "This worktree has 2 uncommitted changes and 1 commit on eng-2-x not on any remote. Close and delete loses it; Keep worktree leaves it on disk.",
  );
  assert.equal(unpushedWarning(""), "");
});

test("the confirm step asks about the row by its title", () => {
  assert.equal(closeAsk("Flaky CI"), "Close Flaky CI? d or ⏎ to confirm, Esc to cancel");
  assert.equal(closeAsk("Flaky CI", true), "Close Flaky CI? ⏎ deletes the worktree and its work, w keeps it, Esc to cancel");
});

const pick = (choices) => choices.map(({ key, label, primary, keep, discard, does }) => ({ key, label, primary, keep, discard, does }));

test("a worktree with unpushed work offers Close and delete first and Keep worktree", () => {
  assert.deepEqual(pick(closeChoices({ kind: "task", ticket: "ENG-2" }, "Validation", true, true)), [
    {
      key: "⏎",
      label: "Close and delete",
      primary: true,
      keep: false,
      discard: true,
      does: "Stop the sessions, cancel its open cards, delete the worktree and local branch with the unpushed work and move ENG-2 to Validation unless it is done",
    },
    {
      key: "w",
      label: "Keep worktree",
      primary: false,
      keep: true,
      discard: false,
      does: "Stop the sessions, cancel its open cards and move ENG-2 to Validation unless it is done; the worktree and branch stay",
    },
  ]);
  assert.deepEqual(
    pick(closeChoices({ kind: "chat" }, undefined, true, true)).map((c) => [c.key, c.label, c.discard, c.does]),
    [
      ["⏎", "Close and delete", true, "Stop its session and delete its worktree with the unpushed work"],
      ["w", "Keep worktree", false, "Stop its session; the worktree stays"],
    ],
  );
});

test("a clean worktree closes plainly, and a directory hopper did not make offers no keep", () => {
  assert.deepEqual(
    pick(closeChoices({ kind: "task" }, undefined, true, false)).map((c) => [c.key, c.label, c.keep, c.discard]),
    [
      ["⏎", "Close task", false, false],
      ["w", "Keep worktree", true, false],
    ],
  );
  assert.deepEqual(
    pick(closeChoices({ kind: "task" }, undefined, false, false)).map((c) => [c.key, c.label, c.does]),
    [["⏎", "Close task", "Stop the sessions and cancel its open cards"]],
  );
});

test("why d cannot close a row", () => {
  const task = { kind: "task", actions: ["close"] };
  assert.equal(closeBlocked(task, undefined), "");
  assert.equal(closeBlocked(task, "ENG-2 has run r-1 with steps not finished; deny or finish them first"), "ENG-2 has run r-1 with steps not finished; deny or finish them first");
  assert.equal(
    closeBlocked({ kind: "task", actions: [], pr: { number: 7, state: "open" } }, undefined),
    "PR #7 is open; merge it from its card, or close the PR on GitHub first",
  );
  assert.equal(closeBlocked({ kind: "task", actions: [] }, undefined), "hopper does not offer to close it now");
  assert.equal(closeBlocked({ kind: "chat", actions: [] }, undefined), "");
  assert.equal(closeBlocked({ kind: "chat", actions: [] }, "t-1 has run r-2 with steps not finished; deny or finish them first"), "t-1 has run r-2 with steps not finished; deny or finish them first");
});
