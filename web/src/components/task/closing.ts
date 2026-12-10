// closeDoes says what closing the task by hand does.
export function closeDoes(ticket: string | undefined, closeState: string | undefined, removes: boolean): string {
  const parts = ["Stop the sessions", "cancel its open cards"];
  if (removes) parts.push("remove the worktree and local branch");
  if (ticket && closeState) parts.push(`move ${ticket} to ${closeState} unless it is done`);
  return parts.join(", ").replace(/, ([^,]*)$/, " and $1");
}
