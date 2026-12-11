import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { createChat, type Row } from "~/api/client";
import { keys, useRepos } from "~/api/queries";
import { Action, Actions, ErrorText } from "~/components/requests/common";
import { useModalKeys } from "~/lib/keys";
import { repoKey } from "./parents";

interface Props {
  onChat: (row: Row) => void;
  onCancel: () => void;
}

// NewChatForm asks which repo a new chat works in, picked by click or by 1 to
// 9; a repo with a warm spare starts at once.
export function NewChatForm({ onChat, onCancel }: Props) {
  const client = useQueryClient();
  const repos = useRepos();
  const list = repos.data ?? [];
  const [starting, setStarting] = useState("");
  const [error, setError] = useState("");

  const chat = async (repo: string) => {
    if (starting) return;
    setStarting(repo);
    setError("");
    try {
      const row = await createChat(repo);
      await client.invalidateQueries({ queryKey: keys.view });
      onChat(row);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      setStarting("");
    }
  };

  useModalKeys((e) => {
    if (e.key === "Escape") {
      if (!starting) onCancel();
      return true;
    }
    const i = list.findIndex((_, i) => repoKey(i) === e.key);
    if (i >= 0) void chat(list[i].name);
    // While Ben picks, no other key reaches the page.
    return true;
  });

  return (
    <div className="no-scrollbar h-full overflow-y-auto px-6 pt-5 pb-8">
      <h2 className="text-page font-medium text-blue-800 dark:text-white">New chat</h2>
      <p className="mt-1.5 text-note text-muted-foreground">Starts an agent in a fresh worktree of the repo.</p>
      <div className="mt-5 grid max-w-xl gap-4">
        <div className="grid gap-1.5" role="group" aria-label="Repo for the new chat">
          <span className="text-meta text-muted-foreground">Repo</span>
          {repos.isPending && <p className="text-note text-muted-foreground">Loading…</p>}
          {!repos.isPending && list.length === 0 && <p className="text-note text-muted-foreground">No repos are configured.</p>}
          {list.map((r, i) => (
            <Action
              key={r.name}
              className="w-full justify-between font-normal"
              keyLabel={repoKey(i) || undefined}
              label={
                <span className="flex min-w-0 items-baseline gap-2">
                  <span className="truncate">{starting === r.name ? `Starting in ${r.name}…` : r.name}</span>
                  {r.spare && <span className="text-meta text-muted-foreground">warm</span>}
                </span>
              }
              primary={starting === r.name}
              disabled={starting !== "" && starting !== r.name}
              onClick={() => void chat(r.name)}
            />
          ))}
        </div>
        <Actions className="mt-0">
          <Action keyLabel="esc" label="Cancel" disabled={starting !== ""} onClick={onCancel} />
        </Actions>
        {error && <ErrorText className="mt-0">{error}</ErrorText>}
      </div>
    </div>
  );
}
