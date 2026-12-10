import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { createChat, type Row } from "~/api/client";
import { keys } from "~/api/queries";
import { Action, ErrorText } from "~/components/requests/common";
import { useClaimed, useFallbackKeys } from "~/lib/keys";
import { focusWhenShown } from "./Conversation";

interface Props {
  // chatOpen drops c from New chat: the open chat's message box takes it.
  chatOpen: boolean;
  onChat: (row: Row) => void;
  onNewTask: () => void;
}

// QueueActions starts a chat, which takes the warm spare when one is ready,
// or opens the quick-task form. Its c and n are fallbacks: a card or pane that
// uses the same key keeps it, as an open chat's message box keeps c.
export function QueueActions({ chatOpen, onChat, onNewTask }: Props) {
  const client = useQueryClient();
  const [starting, setStarting] = useState(false);
  const [error, setError] = useState("");
  // A key the active card answers is the card's, so its hint goes.
  const cardC = useClaimed("c");
  const cardN = useClaimed("n");

  const chat = async () => {
    if (starting) return;
    setStarting(true);
    setError("");
    try {
      const row = await createChat();
      focusWhenShown(row.id);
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
    return false;
  });

  return (
    <div className="shrink-0 border-b px-4 py-2.5">
      <div className="flex flex-wrap gap-2">
        <Action keyLabel={chatOpen || cardC ? undefined : "c"} label={starting ? "Starting…" : "New chat"} disabled={starting} onClick={() => void chat()} />
        <Action keyLabel={cardN ? undefined : "n"} label="New task" onClick={onNewTask} />
      </div>
      {error && <ErrorText>{error}</ErrorText>}
    </div>
  );
}
