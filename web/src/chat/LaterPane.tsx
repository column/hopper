import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { laterAction, type Later } from "~/api/client";
import { keys } from "~/api/queries";
import { Action, ErrorText } from "~/components/requests/common";
import { useKeys } from "~/lib/keys";

interface Props {
  laters: Later[];
  now: number;
  onClose: () => void;
}

// LaterPane is the tickets scheduled for later: filed in Backlog with hopper
// later, which hopper moves to Todo at their time.
export function LaterPane({ laters, now, onClose }: Props) {
  const client = useQueryClient();
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [done, setDone] = useState("");

  useKeys((e) => {
    if (e.key !== "Escape") return false;
    onClose();
    return true;
  });

  const act = async (l: Later, action: "wake" | "drop") => {
    setBusy(l.id);
    setError("");
    setDone("");
    try {
      const got = await laterAction(l.id, action);
      setDone(
        action === "wake"
          ? `${l.ticket}: ${got.note ?? "moved to Todo"}`
          : `Dropped ${l.ticket}; it stays in Backlog`,
      );
      await client.invalidateQueries({ queryKey: keys.view });
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy("");
    }
  };

  return (
    <div className="no-scrollbar h-full overflow-y-auto px-6 pt-5 pb-8">
      <div className="flex items-baseline gap-3">
        <h2 className="text-page font-medium text-blue-800 dark:text-white">
          Later
        </h2>
        <Action
          keyLabel="esc"
          label="Close"
          className="ml-auto"
          onClick={onClose}
        />
      </div>
      <p className="mt-1.5 text-note text-muted-foreground">
        Filed in Backlog by a task with hopper later. At its time hopper moves
        it to Todo, and it becomes a task.
      </p>
      {laters.length === 0 ? (
        <p className="mt-2 text-note text-muted-foreground">
          No ticket is scheduled.
        </p>
      ) : (
        <ul
          className="mt-3 max-w-2xl divide-y rounded-md border"
          aria-label="Scheduled tickets"
        >
          {laters.map((l) => (
            <li
              key={l.id}
              className="flex items-center gap-3 px-3 py-2 text-note"
            >
              <span className="w-20 shrink-0 font-mono text-meta text-muted-foreground">
                {l.url ? (
                  <a
                    href={l.url}
                    target="_blank"
                    rel="noreferrer"
                    className="hover:underline"
                  >
                    {l.ticket}
                  </a>
                ) : (
                  l.ticket
                )}
              </span>
              <span className="min-w-0 flex-1 truncate" title={l.title}>
                {l.title}
              </span>
              <span
                className="shrink-0 text-meta text-muted-foreground tabular-nums"
                title={new Date(l.wake_at).toString()}
              >
                {wakes(l.wake_at, now)}
              </span>
              <Action
                label="Wake now"
                className="shrink-0"
                disabled={busy !== ""}
                onClick={() => void act(l, "wake")}
              />
              <Action
                label="Drop"
                className="shrink-0"
                disabled={busy !== ""}
                onClick={() => void act(l, "drop")}
              />
            </li>
          ))}
        </ul>
      )}
      {done && <p className="mt-2 text-note text-muted-foreground">{done}</p>}
      {error && <ErrorText>{error}</ErrorText>}
    </div>
  );
}

// wakes says when a later wakes: its day, and its time when that is soon.
function wakes(at: string, now: number): string {
  const d = new Date(at);
  const hours = (d.getTime() - now) / 3_600_000;
  if (hours <= 0) return "waking";
  const day = d.toLocaleDateString(undefined, {
    weekday: "short",
    month: "short",
    day: "numeric",
  });
  if (hours < 48)
    return `${day} ${d.toLocaleTimeString(undefined, { hour: "numeric", minute: "2-digit" })}`;
  return day;
}
