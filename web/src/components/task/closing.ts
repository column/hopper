// unpushedWarning says why only keeping the worktree is offered, or "" when
// closing may remove it.
export function unpushedWarning(unpushed: string): string {
  return unpushed ? `This worktree has ${unpushed}. Closing would delete it, so only Keep worktree is offered; or push it first.` : "";
}

// closeDoes says what closing the task by hand does.
export function closeDoes(ticket: string | undefined, closeState: string | undefined, removes: boolean): string {
  const parts = ["Stop the sessions", "cancel its open cards"];
  if (removes) parts.push("remove the worktree and local branch");
  if (ticket && closeState) parts.push(`move ${ticket} to ${closeState} unless it is done`);
  return parts.join(", ").replace(/, ([^,]*)$/, " and $1");
}

// closeAsk is the confirm step's question; keepOnly is when only keeping the
// worktree is offered.
export function closeAsk(title: string, keepOnly = false): string {
  return keepOnly ? `Close ${title}? w keeps the worktree, Esc to cancel` : `Close ${title}? d or ⏎ to confirm, Esc to cancel`;
}

// closeBlocked is why d cannot close the row, or "" when it can. The task's
// detail says why; until it loads, an open PR on the row does.
export function closeBlocked(
  row: { kind: string; actions: string[]; pr?: { number: number; state: string } },
  detailBlocked: string | undefined,
): string {
  if (detailBlocked) return detailBlocked;
  if (row.kind === "chat") return "";
  if (row.actions.includes("close")) return "";
  if (row.pr?.state === "open") return `PR #${row.pr.number} is open; merge it from its card, or close the PR on GitHub first`;
  return "hopper does not offer to close it now";
}
