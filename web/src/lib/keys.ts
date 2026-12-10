import { useEffect, useRef } from "react";
import { bubblePhase, capturePhase, dispatch, type Handler, register, type Tier } from "./keytiers";

let listening = false;

function listen() {
  if (listening) return;
  listening = true;
  window.addEventListener("keydown", (e) => dispatch(e, capturePhase), { capture: true });
  window.addEventListener("keydown", (e) => dispatch(e, bubblePhase));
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

export function isDown(e: KeyboardEvent) {
  return e.key === "j" || e.key === "ArrowDown";
}

export function isUp(e: KeyboardEvent) {
  return e.key === "k" || e.key === "ArrowUp";
}
