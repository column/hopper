// What Ben's answers to a review card do, in words for the action bar.

export interface ReviewLike {
  next?: string;
  checkpoint?: string;
  lands?: boolean;
  look?: boolean;
  stage?: string;
  options?: ReadyOption[];
}

// ReadyOption is one of the choices an agent's hopper ready card offers Ben.
// The daemon acts on land, pr, merge, close and a plan's approve; comments sends his draft
// comments; any other action goes back to the agent as his choice.
export interface ReadyOption {
  label: string;
  action: string;
}

// ShownOption is an option on the bar, with the 1-based number Ben's answer
// sends and its key.
export interface ShownOption extends Choice {
  option: number;
  action: string;
}

// readyOptions are the card's options as the bar shows them. Comments show
// only once Ben has drafts to send; the others keep their numbers.
export function readyOptions(r: ReviewLike, drafts: number): ShownOption[] {
  return (r.options ?? []).flatMap((o, i) => {
    if (o.action === "comments" && drafts === 0) return [];
    return [{ option: i + 1, action: o.action, label: o.label, does: optionDoes(o.action, r, drafts) }];
  });
}

function optionDoes(action: string, r: ReviewLike, drafts: number): string {
  const unsent = drafts > 0 ? `. Your ${plural(drafts, "draft")} stay${drafts === 1 ? "s" : ""} unsent` : "";
  switch (action) {
    case "land":
      return `Approve the diff: the coder lands it on main with no PR, then deploys it if the repo deploys${unsent}`;
    case "pr":
      return `Approve the diff: the coder commits, pushes and opens the pull request${unsent}`;
    case "comments":
      return commentsChoice(r, drafts).does;
    case "approve":
      return r.stage === "filing"
        ? `Approve the tickets: hopper files them in Linear, blockers first, and they start${unsent}`
        : `Approve the plan: the agent slices it into tickets${unsent}`;
    case "merge":
      return "Merge the pull request";
    case "close":
      return "Close the task";
    default:
      return `The agent gets your choice${unsent}`;
  }
}

// stageTitle is what a ready card is for, by its stage.
export function stageTitle(stage?: string): string | null {
  switch (stage) {
    case "review":
      return "Ready for agent review";
    case "ben":
      return "Ready for your review";
    case "merge":
      return "Ready to merge";
    case "close":
      return "Ready to close";
    case "coding":
      return "Back to coding";
    case "slicing":
      return "Plan ready";
    case "filing":
      return "Tickets ready to file";
    default:
      return null;
  }
}

// reviewTitle is what a review card is for: a look at a plan ticket's dev
// server before it ships, or its stage's title.
export function reviewTitle(r: ReviewLike): string | null {
  return r.look ? "Look before it ships" : stageTitle(r.stage);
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

export function approval(r: ReviewLike, drafts = 0): Choice {
  const c = approvalOnly(r);
  if (drafts > 0) c.does += `. Your ${plural(drafts, "draft")} stay${drafts === 1 ? "s" : ""} unsent`;
  return c;
}

function approvalOnly(r: ReviewLike): Choice {
  if (r.checkpoint === "before_pr" && r.lands) {
    return { label: "Land on main", does: "Approve the diff: the coder lands it on main with no PR, then deploys it if the repo deploys" };
  }
  if (r.checkpoint === "before_pr") {
    return { label: "Open the PR", does: "Approve the diff: the coder commits, pushes and opens the pull request" };
  }
  if (r.next && !nextIsForBen(r.next)) {
    return { label: "Approve", does: `The agent goes on to: ${r.next}` };
  }
  return { label: "Approve", does: "The agent carries on with its brief" };
}

// commentsChoice is the card's "Send comments": Ben's drafts go to the agent
// as his answer.
export function commentsChoice(r: ReviewLike, drafts: number): Choice {
  const label = "Send comments";
  if (r.checkpoint === "before_pr" || r.stage === "ben") {
    return { label, does: `The coder gets your ${plural(drafts, "comment")} and replies in each thread, then you review the next round` };
  }
  return { label, does: `The agent gets your ${plural(drafts, "comment")} as your answer` };
}

// diffDoc is the diff `v` opens from a review card: the card's own diff
// item, else the task's newest diff snapshot.
export function diffDoc(
  items: { kind: string; doc_id?: string }[],
  docs: { id: string; kind: string; created_at: string }[],
): string | null {
  const item = items.find((it) => it.kind === "diff" && it.doc_id);
  if (item?.doc_id) return item.doc_id;
  const diffs = docs.filter((d) => d.kind === "diff").sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at));
  return diffs[0]?.id ?? null;
}

// draftCount is how many of Ben's comments in threads are drafts.
export function draftCount(threads: { comments: { state: string }[] }[]): number {
  return threads.reduce((n, t) => n + t.comments.filter((c) => c.state === "draft").length, 0);
}

function plural(n: number, word: string): string {
  return `${n} ${word}${n === 1 ? "" : "s"}`;
}

// redirect says what sending the work back does; with the task's agent review
// off, the coder's changes come straight back to Ben.
export function redirect(r: ReviewLike, agentReview = true): Choice {
  if (r.stage === "ben") {
    return { label: "Write a note", does: "The coder gets your note: what to change, or a go-ahead in your own words" };
  }
  if (r.checkpoint === "before_pr") {
    const then = agentReview ? "the agent review runs again" : "the card comes back to you";
    return { label: "Ask for changes", does: `Write what to change; the coder makes the changes, then ${then}` };
  }
  return { label: "Redirect", does: "Write a note; the agent gets it instead of going ahead" };
}
