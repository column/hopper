import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { revokeGrant } from "~/api/client";
import { keys, useGrants } from "~/api/queries";
import { timeLeft } from "~/components/requests/granting";
import { BAD, BANNER, MUTED } from "./classes";

// GrantsStrip is the grants in force: each one's scope, time left and runs
// used, with x to revoke it. The next run it would have covered asks. One
// that ran out since the last fetch is dropped here, as hopper up has.
export function GrantsStrip({ now }: { now: number }) {
  const client = useQueryClient();
  const live = (useGrants().data?.live ?? []).filter((g) => Date.parse(g.expires_at) > now && g.used < g.max_runs);
  const [error, setError] = useState("");
  if (live.length === 0 && !error) return null;

  const revoke = async (id: string) => {
    setError("");
    try {
      await revokeGrant(id);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      void client.invalidateQueries({ queryKey: keys.runGrants });
    }
  };

  return (
    <div className={BANNER} aria-live="polite">
      {live.map((g) => (
        <span key={g.id} className="inline-flex items-center gap-1.5">
          <span>Grant: {g.words}</span>
          <span className={MUTED}>
            · {timeLeft(g.expires_at, now)} · {g.used} of {g.max_runs} runs
          </span>
          <button
            type="button"
            aria-label={`Revoke grant ${g.id}`}
            title="Revoke: the next run it would cover asks you"
            className="cursor-pointer rounded px-1 text-muted-foreground hover:bg-gray-100 hover:text-foreground dark:hover:bg-white/10"
            onClick={() => void revoke(g.id)}
          >
            ×
          </button>
        </span>
      ))}
      {error && <span className={BAD}>{error}</span>}
    </div>
  );
}
