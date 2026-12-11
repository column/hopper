// Badger is the part of navigator that showBadge uses: the Badging API, which
// Chrome offers to an installed app and omits elsewhere.
export interface Badger {
  setAppBadge?(count?: number): Promise<void>;
  clearAppBadge?(): Promise<void>;
}

// showBadge puts count on the app's icon in the dock, or clears it at zero.
// It resolves false where there is no badge to set, or the browser refused.
export async function showBadge(badger: Badger, count: number): Promise<boolean> {
  if (!badger.setAppBadge || !badger.clearAppBadge) return false;
  try {
    if (count > 0) await badger.setAppBadge(count);
    else await badger.clearAppBadge();
    return true;
  } catch {
    return false;
  }
}
