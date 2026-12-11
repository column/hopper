import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { createChat, type Row } from "~/api/client";
import { keys, useRepos } from "~/api/queries";
import { Action, ErrorText } from "~/components/requests/common";
import { useClaimed, useFallbackKeys, useModalKeys } from "~/lib/keys";
import { repoKey } from "./parents";

interface Props {
  onChat: (row: Row) => void;
  onNewTask: () => void;
  onNewParent: () => void;
  onLater: () => void;
  onSettings: () => void;
  // later counts the held tasks and the scheduled tickets.
  later: number;
}

// QueueActions starts a chat, or opens the quick-task form, the parents or
// the Later pane or the settings. New
// chat always asks which repo first: a row of the repos, picked by click or
// by 1 to 9, which takes that repo's warm spare when one is ready. Its c, n,
// p, l and , are fallbacks: a card or pane that uses the same key keeps it.
export function QueueActions({ onChat, onNewTask, onNewParent, onLater, onSettings, later }: Props) {
  const client = useQueryClient();
  const repos = useRepos().data ?? [];
  const [choosing, setChoosing] = useState(false);
  const [starting, setStarting] = useState("");
  const [error, setError] = useState("");
  // A key the active card answers is the card's, so its hint goes.
  const cardC = useClaimed("c");
  const cardN = useClaimed("n");
  const cardP = useClaimed("p");
  const cardL = useClaimed("l");
  const cardComma = useClaimed(",");

  const chat = async (repo: string) => {
    if (starting) return;
    setChoosing(false);
    setStarting(repo);
    setError("");
    try {
      const row = await createChat(repo);
      await client.invalidateQueries({ queryKey: keys.view });
      onChat(row);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setStarting("");
    }
  };

  const choose = () => {
    if (starting) return;
    setError("");
    setChoosing(true);
  };

  useModalKeys((e) => {
    if (e.key === "Escape") {
      setChoosing(false);
      return true;
    }
    const i = repos.findIndex((_, i) => repoKey(i) === e.key);
    if (i >= 0) void chat(repos[i].name);
    // While Ben picks, no other key reaches the page.
    return true;
  }, choosing);

  useFallbackKeys((e) => {
    if (e.key === "c") {
      choose();
      return true;
    }
    if (e.key === "n") {
      onNewTask();
      return true;
    }
    if (e.key === "p") {
      onNewParent();
      return true;
    }
    if (e.key === "l") {
      onLater();
      return true;
    }
    if (e.key === ",") {
      onSettings();
      return true;
    }
    return false;
  });

  return (
    <div className="shrink-0 border-b px-4 py-2.5">
      <div className="flex flex-wrap items-center gap-2">
        <Action
          keyLabel={cardC ? undefined : "c"}
          label={starting ? `Starting in ${starting}…` : "New chat"}
          primary={choosing}
          disabled={starting !== ""}
          onClick={() => (choosing ? setChoosing(false) : choose())}
        />
        <Action keyLabel={cardN ? undefined : "n"} label="New task" onClick={onNewTask} />
        <Action keyLabel={cardP ? undefined : "p"} label="Parents" onClick={onNewParent} />
        <Action keyLabel={cardL ? undefined : "l"} label={later > 0 ? `Later · ${later}` : "Later"} onClick={onLater} />
        <Action keyLabel={cardComma ? undefined : ","} label="Settings" onClick={onSettings} />
      </div>
      {choosing && (
        <div className="mt-2 flex flex-wrap items-center gap-2" role="group" aria-label="Repo for the new chat">
          <span className="text-meta text-muted-foreground">Which repo?</span>
          {repos.map((r, i) => (
            <Action key={r.name} keyLabel={repoKey(i) || undefined} label={r.spare ? `${r.name} · warm` : r.name} onClick={() => void chat(r.name)} />
          ))}
          <Action keyLabel="esc" label="Cancel" onClick={() => setChoosing(false)} />
        </div>
      )}
      {error && <ErrorText>{error}</ErrorText>}
    </div>
  );
}
