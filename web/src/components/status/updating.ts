import type { PageUpdate } from "../../api/client";

export interface UpdateBanner {
  text: string;
  // bad asks Ben to restart hopper up; otherwise it restarts itself.
  bad: boolean;
}

// updateBanner is the notice for a daemon build hopper up has not caught up
// with: waiting for a run to end, or unable to update itself. Null while it
// updates itself or has caught up.
export function updateBanner(u: PageUpdate | null): UpdateBanner | null {
  const build = u?.commit ? ` (${u.commit.slice(0, 7)})` : "";
  if (u?.error) return { text: `hopper updated on the box${build}: ${u.error}. Restart hopper up.`, bad: true };
  if (u?.waiting) return { text: `hopper updated on the box${build}. hopper up restarts into it when the run in flight ends.`, bad: false };
  return null;
}
