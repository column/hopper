import { useEffect, useRef } from "react";

// modals counts the open modals. While one is open only its keys run.
let modals = 0;

// A key handler returns true when it used the key. Keys typed into a text box or
// a select, held with a modifier, or used by another handler are left alone. A handler
// registered with first sees keys before the others, whenever it mounted.
export function useKeys(handler: (e: KeyboardEvent) => boolean, first = false) {
  useKeyHandler(handler, first, false);
}

// useModalKeys is useKeys for a modal: while it is mounted, no other handler
// sees a key.
export function useModalKeys(handler: (e: KeyboardEvent) => boolean) {
  useKeyHandler(handler, true, true);
}

function useKeyHandler(handler: (e: KeyboardEvent) => boolean, first: boolean, modal: boolean) {
  const latest = useRef(handler);
  useEffect(() => {
    latest.current = handler;
  });
  useEffect(() => {
    if (modal) modals++;
    const onKey = (e: KeyboardEvent) => {
      if (!modal && modals > 0) return;
      if (e.defaultPrevented) return;
      if (e.metaKey || e.ctrlKey || e.altKey || e.isComposing) return;
      const target = e.target as HTMLElement | null;
      if (target && ["TEXTAREA", "INPUT", "SELECT"].includes(target.tagName)) return;
      if (latest.current(e)) e.preventDefault();
    };
    window.addEventListener("keydown", onKey, { capture: first });
    return () => {
      if (modal) modals--;
      window.removeEventListener("keydown", onKey, { capture: first });
    };
  }, [first, modal]);
}

export function isDown(e: KeyboardEvent) {
  return e.key === "j" || e.key === "ArrowDown";
}

export function isUp(e: KeyboardEvent) {
  return e.key === "k" || e.key === "ArrowUp";
}
