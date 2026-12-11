// unpushedWarning names the work closing would delete with the worktree, or
// "" when there is none.
export function unpushedWarning(unpushed: string): string {
  return unpushed ? `This worktree has ${unpushed}. Close and delete loses it; Keep worktree leaves it on disk.` : "";
}

// closeDoes says what closing the task by hand does; "discard" removes a
// worktree with unpushed work.
export function closeDoes(ticket: string | undefined, closeState: string | undefined, removes: boolean | "discard"): string {
  const parts = ["Stop the sessions", "cancel its open cards"];
  if (removes === "discard") parts.push("delete the worktree and local branch with the unpushed work");
  else if (removes) parts.push("remove the worktree and local branch");
  if (ticket && closeState) parts.push(`move ${ticket} to ${closeState} unless it is done`);
  return parts.join(", ").replace(/, ([^,]*)$/, " and $1");
}

// closeAsk is the confirm step's question; discards is when ⏎ would delete
// unpushed work.
export function closeAsk(title: string, discards = false): string {
  return discards
    ? `Close ${title}? ⏎ deletes the worktree and its work, w keeps it, Esc to cancel`
    : `Close ${title}? d or ⏎ to confirm, Esc to cancel`;
}

export interface CloseChoice {
  key: "⏎" | "w";
  label: string;
  primary: boolean;
  keep: boolean;
  discard: boolean;
  does: string;
}

// closeChoices are the confirm step's buttons besides Cancel. A row whose
// worktree goes offers Keep worktree beside the close; with unpushed work, or
// when the check for it failed, the close is Close and delete and discards it.
export function closeChoices(
  row: { kind: string; ticket?: string },
  closeState: string | undefined,
  removes: boolean,
  atRisk: boolean,
): CloseChoice[] {
  const chat = row.kind === "chat";
  const does = (removes: boolean | "discard") => {
    if (!chat) return closeDoes(row.ticket, closeState, removes);
    if (removes === "discard") return "Stop its session and delete its worktree with the unpushed work";
    return removes ? "Stop its session and remove its worktree" : "Stop its session";
  };
  const close: CloseChoice = {
    key: "⏎",
    label: `Close ${row.kind === "chat" || row.kind === "plan" ? row.kind : "task"}`,
    primary: true,
    keep: false,
    discard: false,
    does: does(removes),
  };
  if (!removes) return [close];
  if (atRisk) {
    close.label = "Close and delete";
    close.discard = true;
    close.does = does("discard");
  }
  const keep: CloseChoice = {
    key: "w",
    label: "Keep worktree",
    primary: false,
    keep: true,
    discard: false,
    does: `${does(false)}; ${chat ? "the worktree stays" : "the worktree and branch stay"}`,
  };
  return [close, keep];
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
