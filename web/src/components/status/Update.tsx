import { useLive } from "~/api/live";
import { BAD, BANNER, MUTED } from "./classes";
import { updateBanner } from "./updating";

// UpdateNotice says the box runs a newer build than hopper up: that hopper
// up restarts into it once a run ends, or that Ben must restart it.
export function UpdateNotice() {
  const banner = updateBanner(useLive().update);
  if (!banner) return null;
  return (
    <div className={BANNER} role="status">
      <span className={banner.bad ? BAD : MUTED}>{banner.text}</span>
    </div>
  );
}
