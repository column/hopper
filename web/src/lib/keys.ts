import { useEffect, useRef, useSyncExternalStore } from "react";
import { bubblePhase, capturePhase, dispatch, type Handler, register, type Tier } from "./keytiers";

let listening = false;
// keyboardFocus is the element focus moved to after a key, not a click.
let keyboardFocus: EventTarget | null = null;
let lastInput: "key" | "pointer" = "pointer";

function listen() {
  if (listening) return;
  listening = true;
  window.addEventListener("pointerdown", () => (lastInput = "pointer"), { capture: true });
  window.addEventListener("focusin", (e) => (keyboardFocus = lastInput === "key" ? e.target : null), { capture: true });
  window.addEventListener(
    "keydown",
    (e) => {
      lastInput = "key";
      dispatch(e, capturePhase, keyboardFocus);
    },
    { capture: true },
  );
  window.addEventListener("keydown", (e) => dispatch(e, bubblePhase, keyboardFocus));
}

// useKeys registers a key handler; with first it sees keys before the others,
// whenever it mounted.
export function useKeys(handler: Handler, first = false) {
  useKeyHandler(handler, first ? "first" : "normal", true);
}

// useModalKeys is useKeys for a modal: while it is mounted and active, no
// other handler sees a key.
export function useModalKeys(handler: Handler, active = true) {
  useKeyHandler(handler, "modal", active);
}

// useFallbackKeys is for page-wide keys: the handler sees only a key that no
// card, pane or other handler used.
export function useFallbackKeys(handler: Handler) {
  useKeyHandler(handler, "fallback", true);
}

function useKeyHandler(handler: Handler, tier: Tier, active: boolean) {
  const latest = useRef(handler);
  useEffect(() => {
    latest.current = handler;
  });
  useEffect(() => {
    if (!active) return;
    listen();
    return register(tier, latest);
  }, [tier, active]);
}

// claims counts the cards holding each key, so the page-wide buttons can drop
// a key hint a card takes over.
const claims = new Map<string, number>();
const claimWatchers = new Set<() => void>();

// useClaim says the active card answers keys, which the page-wide fallbacks
// then never see.
export function useClaim(keys: string[], active: boolean) {
  const joined = keys.join("");
  useEffect(() => {
    if (!active) return;
    const held = [...joined];
    for (const k of held) claims.set(k, (claims.get(k) ?? 0) + 1);
    claimWatchers.forEach((w) => w());
    return () => {
      for (const k of held) {
        const n = (claims.get(k) ?? 1) - 1;
        if (n > 0) claims.set(k, n);
        else claims.delete(k);
      }
      claimWatchers.forEach((w) => w());
    };
  }, [joined, active]);
}

// useClaimed says whether a card has claimed key.
export function useClaimed(key: string): boolean {
  return useSyncExternalStore(
    (w) => {
      claimWatchers.add(w);
      return () => claimWatchers.delete(w);
    },
    () => claims.has(key),
  );
}

export function isDown(e: KeyboardEvent) {
  return e.key === "j" || e.key === "ArrowDown";
}

export function isUp(e: KeyboardEvent) {
  return e.key === "k" || e.key === "ArrowUp";
}
