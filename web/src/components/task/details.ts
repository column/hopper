import { useEffect, useState } from "react";
import { isToggleKey } from "~/components/terminal/mackeys";
import { cycle } from "~/components/terminal/tabs";
import type { TerminalState } from "~/components/terminal/useTerminal";
import { useFallbackKeys } from "~/lib/keys";
import { modalOpen } from "~/lib/keytiers";

type Store = Pick<Storage, "getItem" | "setItem">;

// readDetails is whether Ben last left Details open on this kind of page.
export function readDetails(storage: Store | undefined, key: string): boolean {
  try {
    return storage?.getItem(key) === "open";
  } catch {
    return false;
  }
}

export function writeDetails(storage: Store | undefined, key: string, open: boolean) {
  try {
    storage?.setItem(key, open ? "open" : "closed");
  } catch {
    // The page works without it; Details just starts closed.
  }
}

function browserStorage(): Store | undefined {
  try {
    return typeof localStorage === "undefined" ? undefined : localStorage;
  } catch {
    return undefined;
  }
}

export interface Details {
  open: boolean;
  toggle: () => void;
  // focus is whether the terminal shown takes the cursor once it mounts:
  // Details was opened by ⌘b.
  focus: boolean;
  // term is the page's terminal state with showing a run's output opening
  // Details, where that output is.
  term: TerminalState;
}

// DocRoute is a doc the page's route names, which holds Details open; leave
// goes back to the page's own route.
export interface DocRoute {
  shown: boolean;
  leave: () => void;
}

// useDetails is a page's Details, the terminals and docs beside what Ben
// reads, remembered under key, and held open while doc is shown. i toggles
// it. While it is shut, the terminal keys open it and do what they do
// there: { and } move between tabs, ⌘b puts the cursor in the terminal.
// Shutting it on a doc leaves the doc's route too.
export function useDetails(key: string, term: TerminalState, tabs: readonly { id: string }[], doc?: DocRoute): Details {
  const [kept, setKept] = useState(() => readDetails(browserStorage(), key));
  const [focus, setFocus] = useState(false);
  const open = kept || !!doc?.shown;
  const show = (next: boolean) => {
    setKept(next);
    writeDetails(browserStorage(), key, next);
    if (!next) setFocus(false);
    if (!next && doc?.shown) doc.leave();
  };
  // The terminal pane's own ⌘b handler is not mounted while Details is shut.
  useEffect(() => {
    if (open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented || !isToggleKey(e) || modalOpen()) return;
      e.preventDefault();
      setFocus(true);
      show(true);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  });
  useEffect(() => {
    if (term.output) setKept(true);
  }, [term.output]);
  useFallbackKeys((e) => {
    if (e.key === "i") {
      show(!open);
      return true;
    }
    if (!open && (e.key === "{" || e.key === "}") && tabs.length > 0) {
      const current = tabs.find((t) => t.id === term.tab) ?? tabs[0];
      term.show(cycle(tabs, current.id, e.key === "}" ? 1 : -1));
      show(true);
      return true;
    }
    return false;
  });
  return {
    open,
    toggle: () => show(!open),
    focus,
    term: {
      ...term,
      showOutput: (t) => {
        setKept(true);
        term.showOutput(t);
      },
      onExecuting: (t) => {
        setKept(true);
        term.onExecuting(t);
      },
    },
  };
}
