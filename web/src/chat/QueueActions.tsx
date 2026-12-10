import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { type ChatRepo, createChat, type Row } from "~/api/client";
import { keys, useRepos } from "~/api/queries";
import { Action, ErrorText } from "~/components/requests/common";
import { useClaimed, useFallbackKeys } from "~/lib/keys";

interface Props {
  onChat: (row: Row) => void;
  onNewTask: () => void;
  onNewParent: () => void;
}

// CHAT_REPO keeps the repo Ben last started a chat in, across reloads.
const CHAT_REPO = "hopper-chat-repo";

// chosenRepo is the repo Ben last picked while the daemon still has it, else
// "" for the daemon's default.
function chosenRepo(repos: ChatRepo[], picked: string): string {
  return repos.some((r) => r.name === picked) ? picked : "";
}

// QueueActions starts a chat in the repo picked beside it, which takes that
// repo's warm spare when one is ready, or opens the quick-task or parent form.
// Its c, n and p are fallbacks: a card or pane that uses the same key keeps it.
export function QueueActions({ onChat, onNewTask, onNewParent }: Props) {
  const client = useQueryClient();
  const repos = useRepos().data ?? [];
  const [picked, setPicked] = useState(() => localStorage.getItem(CHAT_REPO) ?? "");
  const repo = chosenRepo(repos, picked);
  const [starting, setStarting] = useState(false);
  const [error, setError] = useState("");
  // A key the active card answers is the card's, so its hint goes.
  const cardC = useClaimed("c");
  const cardN = useClaimed("n");
  const cardP = useClaimed("p");

  const pick = (name: string) => {
    setPicked(name);
    localStorage.setItem(CHAT_REPO, name);
  };

  const chat = async () => {
    if (starting) return;
    setStarting(true);
    setError("");
    try {
      const row = await createChat(repo);
      await client.invalidateQueries({ queryKey: keys.view });
      onChat(row);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setStarting(false);
    }
  };

  useFallbackKeys((e) => {
    if (e.key === "c") {
      void chat();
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
    return false;
  });

  return (
    <div className="shrink-0 border-b px-4 py-2.5">
      <div className="flex flex-wrap items-center gap-2">
        <Action keyLabel={cardC ? undefined : "c"} label={starting ? "Starting…" : "New chat"} disabled={starting} onClick={() => void chat()} />
        <Action keyLabel={cardN ? undefined : "n"} label="New task" onClick={onNewTask} />
        <Action keyLabel={cardP ? undefined : "p"} label="New parent" onClick={onNewParent} />
        {repos.length > 1 && (
          <Select value={repo || (repos.find((r) => r.default)?.name ?? "")} disabled={starting} onValueChange={pick}>
            <SelectTrigger
              size="sm"
              variant="outline"
              aria-label="Repo for a new chat"
              title="The repo a new chat starts in; warm ones start at once"
              className="min-w-0 font-normal"
            >
              <SelectValue />
            </SelectTrigger>
            {/* Focus left on the trigger would keep c, n and p from the page. */}
            <SelectContent position="popper" align="start" onCloseAutoFocus={(e) => e.preventDefault()}>
              {repos.map((r) => (
                <SelectItem key={r.name} value={r.name}>
                  {r.name}
                  {r.spare ? " · warm" : ""}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        )}
      </div>
      {error && <ErrorText>{error}</ErrorText>}
    </div>
  );
}
