import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { finalState, type StepEnd, streamOutput } from "../api";
import { duration, type OutputTarget } from "../requests/Run";
import { cleanOutput } from "../text";

// The page keeps the end of a long output; all of it is in the laptop's files.
const keepChars = 1 << 20;
// Within this many pixels of the bottom, new output keeps the view at the bottom.
const stickSlack = 24;

interface Output {
  text: string;
  // How much of the start is not shown: bytes the stream left out, then
  // characters the page dropped.
  skipped: number;
}

const empty: Output = { text: "", skipped: 0 };

function append(o: Output, chunk: string, gap: number): Output {
  const text = o.text + chunk;
  const over = Math.max(0, text.length - keepChars);
  return { text: over > 0 ? text.slice(over) : text, skipped: o.skipped + gap + over };
}

export function RunPane({ target }: { target: OutputTarget }) {
  const [{ text, skipped }, setOut] = useState(empty);
  const [state, setState] = useState<StepEnd | null>(null);
  const view = useRef<HTMLPreElement>(null);
  const stick = useRef(true);

  useEffect(() => {
    setOut(empty);
    setState(null);
    stick.current = true;
    return streamOutput(target.runId, target.step, {
      reset: () => setOut(empty),
      output: (chunk, gap) => setOut((o) => append(o, chunk, gap)),
      state: setState,
    });
  }, [target.runId, target.step]);

  useLayoutEffect(() => {
    const el = view.current;
    if (el && stick.current) el.scrollTop = el.scrollHeight;
  }, [text]);

  const onScroll = () => {
    const el = view.current;
    if (el) stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < stickSlack;
  };

  return (
    <div className="run-view">
      <p className="run-view-head">
        {target.runId} · step {target.step} · <StepLine state={state} />
      </p>
      <pre ref={view} className="run-output" onScroll={onScroll}>
        {skipped > 0 && <span className="skipped">… {skipped} earlier characters are only in the output files on this laptop{"\n"}</span>}
        {cleanOutput(text)}
        {text === "" && state && !finalState(state.state) && <span className="skipped">no output yet</span>}
      </pre>
    </div>
  );
}

function StepLine({ state }: { state: StepEnd | null }) {
  if (!state) return <span>connecting</span>;
  if (!finalState(state.state)) return <span className={`run-state ${state.state}`}>{state.state === "approved" ? "waiting to start" : state.state}</span>;
  const parts: string[] = [state.state];
  if (state.exit_code !== undefined) parts.push(`exit ${state.exit_code}`);
  if (state.started_at && state.ended_at) parts.push(duration(Date.parse(state.ended_at) - Date.parse(state.started_at)));
  return <span className={`run-state ${state.state}`}>{parts.join(" · ")}</span>;
}
