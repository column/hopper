import type { Row } from "../api/client";

// shownTask is the task the page shows: the queue's row for it, else, for a
// task not in the queue since it was selected (a link to a closed ticket's
// task, from the plan or from hopper plan decided), the task from its
// detail. A selected task that was in the queue and left it, as when Ben
// closes it, shows nothing, so the selection moves on. hold says to wait for the detail
// before moving the selection on.
export function shownTask(
  queued: Row | null,
  queuedSinceSelected: boolean,
  taskId: string | undefined,
  detail: { task?: Row; pending: boolean },
): { row: Row | null; hold: boolean } {
  if (queued || queuedSinceSelected || !taskId) return { row: queued, hold: false };
  if (detail.task?.id === taskId) return { row: detail.task, hold: true };
  return { row: null, hold: detail.pending };
}
