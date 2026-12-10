// spoken is a length in minutes as Ben reads it.
export function spoken(mins: number): string {
  const h = Math.floor(mins / 60);
  const m = mins % 60;
  if (h === 0) return `${m} minute${m === 1 ? "" : "s"}`;
  if (m === 0) return `${h} hour${h === 1 ? "" : "s"}`;
  return `${h}h ${m}m`;
}

// asDuration is minutes as a duration hopper up reads.
export function asDuration(mins: number): string {
  const h = Math.floor(mins / 60);
  const m = mins % 60;
  return h === 0 ? `${m}m` : m === 0 ? `${h}h` : `${h}h${m}m`;
}

const shorter = [10, 30, 60, 120, 240];

// lengths are what Ben may choose on the card: what was asked, or shorter.
export function lengths(asked: number): number[] {
  return [asked, ...shorter.filter((m) => m < asked)];
}

// timeLeft is how long a live grant has, as the strip shows it.
export function timeLeft(expiresAt: string, now: number): string {
  const ms = Date.parse(expiresAt) - now;
  if (!Number.isFinite(ms) || ms <= 0) return "ending";
  const mins = Math.ceil(ms / 60_000);
  return mins < 60 ? `${mins}m left` : `${Math.floor(mins / 60)}h ${mins % 60}m left`;
}
