import { Action } from "~/components/requests/common";
import { useClaimed, useFallbackKeys } from "~/lib/keys";

interface Props {
  onNewChat: () => void;
  onNewTask: () => void;
  onNewPlan: () => void;
  onNewParent: () => void;
  onLater: () => void;
  onSettings: () => void;
  // later counts the tickets scheduled for later.
  later: number;
}

// QueueActions opens the new-chat, quick-task or new-plan form, the parents,
// the tickets scheduled for later or the settings. Its c, n, m, p, l and , are fallbacks: a
// card or pane that uses the same key keeps it.
export function QueueActions({ onNewChat, onNewTask, onNewPlan, onNewParent, onLater, onSettings, later }: Props) {
  // A key the active card answers is the card's, so its hint goes.
  const cardC = useClaimed("c");
  const cardN = useClaimed("n");
  const cardM = useClaimed("m");
  const cardP = useClaimed("p");
  const cardL = useClaimed("l");
  const cardComma = useClaimed(",");

  useFallbackKeys((e) => {
    if (e.key === "c") {
      onNewChat();
      return true;
    }
    if (e.key === "n") {
      onNewTask();
      return true;
    }
    if (e.key === "m") {
      onNewPlan();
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
        <Action keyLabel={cardC ? undefined : "c"} label="New chat" onClick={onNewChat} />
        <Action keyLabel={cardN ? undefined : "n"} label="New task" onClick={onNewTask} />
        <Action keyLabel={cardM ? undefined : "m"} label="New plan" onClick={onNewPlan} />
        <Action keyLabel={cardP ? undefined : "p"} label="Parents" onClick={onNewParent} />
        <Action keyLabel={cardL ? undefined : "l"} label={later > 0 ? `Later · ${later}` : "Later"} onClick={onLater} />
        <Action keyLabel={cardComma ? undefined : ","} label="Settings" onClick={onSettings} />
      </div>
    </div>
  );
}
