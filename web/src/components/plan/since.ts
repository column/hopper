import type { Decided, Doc, PlanEvent, PlanView, Said } from "../../api/client";

// Anchor is where Since you last looked starts for this visit: the plan's
// looked_seq and looked_at as the visit's first fresh snapshot had them.
export interface Anchor {
  seq: number;
  at?: string;
}

export type EventKind = PlanEvent["kind"];

export const kindOrder: EventKind[] = ["shipped", "validated", "failed", "done", "dropped"];

export const kindNames: Record<EventKind, string> = {
  shipped: "Shipped",
  validated: "Validated",
  failed: "Failed",
  done: "Done",
  dropped: "Dropped",
};

// SinceGroup is the new events of one kind, newest first.
export interface SinceGroup {
  kind: EventKind;
  events: PlanEvent[];
}

// sinceLooked is what happened to the plan's tickets after the anchor,
// grouped by kind in kindOrder, empty kinds left out.
export function sinceLooked(recent: readonly PlanEvent[] | undefined, anchor: Anchor): SinceGroup[] {
  const fresh = (recent ?? []).filter((e) => e.seq > anchor.seq);
  return kindOrder.map((kind) => ({ kind, events: fresh.filter((e) => e.kind === kind) })).filter((g) => g.events.length > 0);
}

// decidedSince is what hopper decided for Ben after the anchor, by the
// event that recorded each decision.
export function decidedSince(decided: readonly Decided[] | undefined, anchor: Anchor): Decided[] {
  return (decided ?? []).filter((d) => d.seq > anchor.seq);
}

// sinceSummary is the section's one line: "shipped ENG-1, ENG-2 · validated
// 1 · decided 4", naming tickets for what shipped, done or dropped and
// counting the rest.
export function sinceSummary(groups: readonly SinceGroup[], decided: number): string {
  const named = new Set<EventKind>(["shipped", "done", "dropped"]);
  const parts = groups.map((g) => {
    const label = kindNames[g.kind].toLowerCase();
    if (!named.has(g.kind)) return `${label} ${g.events.length}`;
    const tickets = [...new Set(g.events.map((e) => e.ticket).filter(Boolean))];
    return tickets.length > 0 && tickets.length <= 3 ? `${label} ${tickets.join(", ")}` : `${label} ${g.events.length}`;
  });
  if (decided > 0) parts.push(`decided ${decided}`);
  return parts.join(" · ");
}

// lookInterval is the least time between two looks the page records.
export const lookInterval = 30_000;

// Looked is what the page last told the daemon Ben saw.
export interface Looked {
  seq: number;
  at: number;
}

// lookDue says when the page should record that Ben saw the snapshot at seq:
// 0 for now, a wait in milliseconds, or null for not at all. The first
// snapshot of a visit is recorded at once. After that, a snapshot is
// recorded while the tab is visible, at most every lookInterval, and only
// when it shows something new for the section: a ticket outcome or a
// decision after the one last recorded.
export function lookDue(seq: number, shown: readonly { seq: number }[], last: Looked | null, now: number, visible: boolean): number | null {
  if (!visible) return null;
  if (!last) return 0;
  if (seq <= last.seq || !shown.some((e) => e.seq > last.seq)) return null;
  return Math.max(0, last.at + lookInterval - now);
}

// lookShown is whether the page may record a look at a snapshot: once the
// visit has its anchor, so the section has shown what came after it, and
// only for a snapshot fetched on this visit. A cached snapshot can be ahead
// of the saved look; recording it before the fresh one sets the anchor
// would hide what it holds from the section.
export function lookShown(anchor: Anchor | null, fetchedAt: number, openedAt: number): boolean {
  return anchor !== null && fetchedAt >= openedAt;
}

// visitAnchor is the visit's anchor: the one it has, or else the saved look
// of a snapshot fetched since the page opened. A snapshot cached from an
// earlier visit may predate that visit's own look, and would show the same
// outcomes as new again.
export function visitAnchor(have: Anchor | null, plan: Pick<PlanView, "looked_seq" | "looked_at"> | undefined, fetchedAt: number, openedAt: number): Anchor | null {
  if (have || !plan || fetchedAt < openedAt) return have;
  return { seq: plan.looked_seq, at: plan.looked_at };
}

// planDocs is the plan doc and its earlier revisions, newest first: the
// plan's markdown docs with the current plan doc's title.
export function planDocs(plan: Pick<PlanView, "doc_id">, docs: readonly Doc[]): Doc[] {
  const current = docs.find((d) => d.id === plan.doc_id);
  if (!current) return [];
  const same = docs.filter((d) => d.id !== current.id && d.kind === "markdown" && d.title === current.title);
  same.sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at));
  return [current, ...same];
}

// hopperLine is the one line a hopper message that woke the plan agent shows
// as: its first sentence, after the skill it names.
export function hopperLine(said: Pick<Said, "body">): string {
  const body = said.body.trim().replace(/^Use the `[^`]+` skill[^\n]*?Follow that skill exactly\.\s*/, "");
  const line = body.split("\n").find((l) => l.trim() !== "")?.trim() ?? "";
  const end = line.search(/[.:](\s|$)/);
  return end >= 0 ? line.slice(0, end + 1) : line;
}
