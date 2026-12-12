// What the PR cards say and send: the reviewers pick list, merge and close.

export const maxPicks = 10;
export const closeCommentLimit = 800;
export const keepOpenLimit = 1000;
export const cardNoteLimit = 1000;

const login = /^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})(?:\/[A-Za-z0-9._-]{1,100})?$/;

export type Why = "first" | "reviewbot_deferred" | "review_required" | "reviewbot_again" | "reviewbot_stuck";

// whyText is why the reviewers card is up now.
export function whyText(why: Why | string): string {
  switch (why) {
    case "reviewbot_deferred":
      return "column-reviewbot deferred to a person";
    case "review_required":
      return "GitHub still needs a review";
    case "reviewbot_again":
      return "The coder pushed since column-reviewbot's review";
    case "reviewbot_stuck":
      return "column-reviewbot still requests changes after two rounds";
    default:
      return "Nobody has been asked yet";
  }
}

export function toggle(picks: string[], who: string): string[] {
  return picks.includes(who) ? picks.filter((p) => p !== who) : [...picks, who];
}

// parseLogins reads logins Ben typed, split on commas or spaces, with any "@"
// dropped. Bad ones come back in bad.
export function parseLogins(text: string): { logins: string[]; bad: string[] } {
  const logins: string[] = [];
  const bad: string[] = [];
  for (const raw of text.split(/[\s,]+/)) {
    const who = raw.replace(/^@/, "");
    if (who === "") continue;
    if (!login.test(who)) bad.push(raw);
    else if (!logins.includes(who)) logins.push(who);
  }
  return { logins, bad };
}

export function requestDoes(picks: string[], number: number): string {
  if (picks.length === 0) return `Pick who to ask with their number, then request them on PR #${number}`;
  return `Ask ${picks.join(", ")} for a review on PR #${number}; hopper waits for them`;
}

// ciText is the PR's CI state in the words the task's chip uses.
export function ciText(ci: string): string {
  const words: Record<string, string> = { pending: "CI running", failing: "CI failed", passing: "CI passed", none: "no CI" };
  return words[ci] ?? `CI ${ci || "unknown"}`;
}

// liveCI is the CI state a PR card shows: the task's PR as GitHub was last
// read, when it is the card's PR, else what the card was raised with.
export function liveCI(raised: string, number: number, pr?: { number: number; ci: string }): string {
  return pr && pr.number === number && pr.ci ? pr.ci : raised;
}

export function shortSHA(head: string): string {
  return head.slice(0, 7);
}

export function closeDoes(ticket: string | undefined, closeState: string | undefined, comment: string): string {
  const parts = ["Stop the sessions", "remove the worktree and local branch"];
  if (ticket) {
    if (comment.trim()) parts.push(`post the comment on ${ticket}`);
    if (closeState) parts.push(`move ${ticket} to ${closeState}`);
  }
  return parts.join(", ").replace(/, ([^,]*)$/, " and $1");
}

// commentCleared reports whether Ben emptied a prefilled closing comment. The
// daemon posts the prefilled one for an empty answer, so closing waits for a
// comment.
export function commentCleared(prefill: string | undefined, draft: string): boolean {
  return (prefill ?? "").trim() !== "" && draft.trim() === "";
}
