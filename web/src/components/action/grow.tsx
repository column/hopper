import { motion, useReducedMotion } from "motion/react";
import { type ReactNode, useLayoutEffect, useRef, useState } from "react";

// Grow eases its height to its content's, so a bar whose buttons change (a
// confirm opening, a form, a card's actions) slides to its new size instead
// of jumping and shoving the pane above it. It clips only while it moves, so
// focus rings at its edges show once it settles.
export function Grow({ children, className }: { children: ReactNode; className?: string }) {
  const inner = useRef<HTMLDivElement>(null);
  const [height, setHeight] = useState<number | "auto">("auto");
  const [moving, setMoving] = useState(false);
  const still = useReducedMotion();
  useLayoutEffect(() => {
    const el = inner.current;
    if (!el) return;
    const ro = new ResizeObserver(() => setHeight(el.offsetHeight));
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  return (
    <motion.div
      initial={false}
      animate={{ height }}
      transition={still ? { duration: 0 } : { type: "spring", duration: 0.28, bounce: 0 }}
      style={{ overflow: moving ? "hidden" : "visible" }}
      onAnimationStart={() => setMoving(true)}
      onAnimationComplete={() => setMoving(false)}
    >
      <div ref={inner} className={className}>
        {children}
      </div>
    </motion.div>
  );
}

// Appear fades its content in as it mounts, so a step that replaces the bar's
// buttons arrives rather than flashing in. flat drops the small rise, for a
// whole pane.
export function Appear({ children, className, flat }: { children: ReactNode; className?: string; flat?: boolean }) {
  const still = useReducedMotion();
  return (
    <motion.div
      className={className}
      initial={still ? false : { opacity: 0, y: flat ? 0 : 4 }}
      animate={{ opacity: 1, y: 0 }}
      transition={{ duration: 0.16, ease: "easeOut" }}
    >
      {children}
    </motion.div>
  );
}
