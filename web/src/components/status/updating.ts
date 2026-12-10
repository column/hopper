import type { PageUpdate } from "../../api/client";

// updateText is the banner for a daemon build hopper up could not update
// itself to, or null while it updates itself or has caught up.
export function updateText(u: PageUpdate | null): string | null {
  if (!u?.error) return null;
  const build = u.commit ? ` (${u.commit.slice(0, 7)})` : "";
  return `hopper updated on the box${build}: ${u.error}. Restart hopper up.`;
}
