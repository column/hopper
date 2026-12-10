import { useLive } from "~/api/live";
import { BAD, BANNER } from "./classes";
import { updateText } from "./updating";

// UpdateNotice asks Ben to restart hopper up when the box runs a newer build
// and hopper up could not update itself to it.
export function UpdateNotice() {
  const text = updateText(useLive().update);
  if (!text) return null;
  return (
    <div className={BANNER} role="status">
      <span className={BAD}>{text}</span>
    </div>
  );
}
