import { createContext, type ReactNode, useContext } from "react";
import { createPortal } from "react-dom";

// BarTarget is the element at the bottom of the task pane that the active
// card's actions render into, so Ben always acts in the same place.
export const BarTarget = createContext<HTMLElement | null>(null);

export function InBar({ children }: { children: ReactNode }) {
  const target = useContext(BarTarget);
  return target ? createPortal(children, target) : null;
}

// BarRow is one action: its button, and in words what it does.
export function BarRow({ button, children }: { button: ReactNode; children: ReactNode }) {
  return (
    <div className="flex items-center gap-3">
      <div className="w-40 shrink-0 [&>button]:w-full [&>button]:justify-between">{button}</div>
      <p className="min-w-0 text-[13px] text-muted-foreground [overflow-wrap:anywhere]">{children}</p>
    </div>
  );
}
