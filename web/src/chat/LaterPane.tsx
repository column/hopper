import { useQueryClient } from "@tanstack/react-query";
import { MessageCircle } from "lucide-react";
import { useState } from "react";
import { laterAction, type Later, type Row } from "~/api/client";
import { keys } from "~/api/queries";
import { Action, ErrorText } from "~/components/requests/common";
import { useKeys } from "~/lib/keys";
import { age } from "~/lib/time";

interface Props {
  held: Row[];
  laters: Later[];
  now: number;
  onPick: (id: string) => void;
  onClose: () => void;
}

// LaterPane is what is not in front of Ben and not being worked on: the
// tasks held on CI, reviewers, a merge, a blocker or their turn to start, and
// the tickets waiting in Backlog for their time, which hopper moves to Todo.
export function LaterPane({ held, laters, now, onPick, onClose }: Props) {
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
        Nothing here needs you. Each comes back to the queue by itself when its
        wait ends.
      </p>

      <h3 className="mt-6 text-body font-medium">Held</h3>
      {held.length === 0 ? (
        <p className="mt-2 text-note text-muted-foreground">
          No task is held.
        </p>
      ) : (
        <ul
          className="mt-3 max-w-2xl divide-y rounded-md border"
          aria-label="Held tasks"
        >
          {held.map((r) => (
            <li
              key={r.id}
              className="cursor-pointer px-3 py-2 text-note hover:bg-gray-50 dark:hover:bg-white/[0.04]"
              onClick={() => onPick(r.id)}
            >
              <div className="flex items-start gap-3">
                <span className="flex min-w-0 flex-1 items-start gap-1.5">
                  {r.kind === "chat" && (
                    <MessageCircle
                      aria-label="Chat"
                      className="mt-[2px] size-3.5 shrink-0 text-muted-foreground"
                    />
                  )}
                  <span className="truncate" title={r.title}>
                    {r.title}
                  </span>
                </span>
                <span className="shrink-0 text-meta text-muted-foreground tabular-nums">
                  {age(r.since, now)}
                </span>
              </div>
              <div className="mt-0.5 flex min-w-0 gap-2 text-meta text-muted-foreground">
                {r.ticket && (
                  <span className="shrink-0 tabular-nums">{r.ticket}</span>
                )}
                <span className="truncate">{r.reason}</span>
              </div>
            </li>
          ))}
        </ul>
      )}

      <h3 className="mt-6 text-body font-medium">Scheduled tickets</h3>
      <p className="mt-1 text-meta text-muted-foreground">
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
