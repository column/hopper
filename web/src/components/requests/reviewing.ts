// What Ben's answers to a review card do, in words for the action bar.

export interface ReviewLike {
  next?: string;
  checkpoint?: string;
}

// A next step addressed to Ben ("Ben: move ENG-1 to Done") is his to do;
// the daemon does not hand it to the agent on approval, so neither does the bar.
const forBen = /^\s*(for\s+)?ben\s*[:,\-–—]/i;

export function nextIsForBen(next?: string): boolean {
  return !!next && forBen.test(next);
}

// forBenText is a next step for Ben without its "Ben:".
export function forBenText(next: string): string {
  return next.replace(forBen, "").trim();
}

export interface Choice {
  label: string;
  does: string;
}

export function approval(r: ReviewLike): Choice {
  if (r.checkpoint === "before_pr") {
    return { label: "Open the PR", does: "Approve the diff: the coder commits, pushes and opens the pull request" };
  }
  if (r.next && !nextIsForBen(r.next)) {
    return { label: "Approve", does: `The agent goes on to: ${r.next}` };
  }
  return { label: "Approve", does: "The agent carries on with its brief" };
}

export function redirect(r: ReviewLike): Choice {
  if (r.checkpoint === "before_pr") {
    return { label: "Ask for changes", does: "Write what to change; the coder gets your note, then the agent review runs again" };
  }
  return { label: "Redirect", does: "Write a note; the agent gets it instead of going ahead" };
}

export type DiffLineKind = "file" | "hunk" | "add" | "del" | "meta" | "context";

// diffLineKind classes one line of `git diff` output for colouring.
export function diffLineKind(line: string): DiffLineKind {
  if (line.startsWith("diff --git ")) return "file";
  if (line.startsWith("@@")) return "hunk";
  if (line.startsWith("+++ ") || line.startsWith("--- ") || line.startsWith("index ") || line.startsWith("new file") ||
    line.startsWith("deleted file") || line.startsWith("similarity ") || line.startsWith("rename ") || line.startsWith("Binary files")) {
    return "meta";
  }
  if (line.startsWith("+")) return "add";
  if (line.startsWith("-")) return "del";
  return "context";
}
