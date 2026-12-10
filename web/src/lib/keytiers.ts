// A key handler returns true when it used the key. Keys typed into a text box or
// a select (native, or the kit's combobox and its open listbox), held with a modifier, or used by another handler are left alone,
// and so is Enter on keyboardFocus, a button or link Ben tabbed to, which
// Enter presses instead. One focused by a click still lets Enter through.
export type Handler = (e: KeyboardEvent) => boolean;

// Handlers run tier by tier, and in the order they mounted within a tier:
// while a modal is mounted, the newest one, on top, is the only handler that
// runs; first handlers see a key before the rest; fallback handlers see only
// a key no other handler used.
export type Tier = "modal" | "first" | "normal" | "fallback";

// first and modal handlers see a key in the capture phase, before any
// element's own handler; the others after it.
export const capturePhase: Tier[] = ["modal", "first"];
export const bubblePhase: Tier[] = ["normal", "fallback"];

interface Entry {
  tier: Tier;
  handler: { current: Handler };
}

const entries: Entry[] = [];

// register adds a handler and returns what removes it.
export function register(tier: Tier, handler: { current: Handler }): () => void {
  const entry: Entry = { tier, handler };
  entries.push(entry);
  return () => {
    const i = entries.indexOf(entry);
    if (i >= 0) entries.splice(i, 1);
  };
}

// dispatch offers a key to the handlers of tiers, in order, until one uses it.
export function dispatch(e: KeyboardEvent, tiers: Tier[], keyboardFocus: unknown = null) {
  if (e.metaKey || e.ctrlKey || e.altKey || e.isComposing) return;
  const target = e.target as { tagName?: string; closest?: (sel: string) => unknown } | null;
  if (target?.tagName && ["TEXTAREA", "INPUT", "SELECT"].includes(target.tagName)) return;
  if (target?.closest?.('[role="combobox"], [role="listbox"]')) return;
  if (e.key === "Enter" && target === keyboardFocus && ["BUTTON", "A"].includes(target?.tagName ?? "")) return;
  const modal = entries.findLast((x) => x.tier === "modal");
  for (const tier of tiers) {
    if (modal && tier !== "modal") return;
    for (const entry of modal ? [modal] : entries.filter((x) => x.tier === tier)) {
      if (e.defaultPrevented) return;
      if (entry.handler.current(e)) {
        e.preventDefault();
        return;
      }
    }
  }
}

// modalOpen says whether a modal holds the keys.
export function modalOpen(): boolean {
  return entries.some((x) => x.tier === "modal");
}
