import { useEffect, useRef } from "react";

// A key handler returns true when it used the key. Keys typed into a text box,
// held with a modifier, or used by another handler are left alone. A handler
// registered with first sees keys before the others, whenever it mounted.
export function useKeys(handler: (e: KeyboardEvent) => boolean, first = false) {
  const latest = useRef(handler);
  useEffect(() => {
    latest.current = handler;
  });
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented) return;
      if (e.metaKey || e.ctrlKey || e.altKey || e.isComposing) return;
      const target = e.target as HTMLElement | null;
      if (target && (target.tagName === "TEXTAREA" || target.tagName === "INPUT")) return;
      if (latest.current(e)) e.preventDefault();
    };
    window.addEventListener("keydown", onKey, { capture: first });
    return () => window.removeEventListener("keydown", onKey, { capture: first });
  }, [first]);
}

export function isDown(e: KeyboardEvent) {
  return e.key === "j" || e.key === "ArrowDown";
}

export function isUp(e: KeyboardEvent) {
  return e.key === "k" || e.key === "ArrowUp";
}
