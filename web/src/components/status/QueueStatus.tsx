import { useLive } from "~/api/live";
import { BastionClock, BastionPrompt } from "./Bastion";
import { Connection } from "./Tailnet";

// QueueStatus says, over the queue, that the page is not live or that a
// bastion is up, and asks Ben to start the bastion, or answer its PIN or
// touch, when runs wait on it. Live with neither, it says nothing; Settings
// shows the connection and the tailnet.
export function QueueStatus({ now }: { now: number }) {
  const { page, link, tailnet, bastion } = useLive();
  const live = page === "live" && link.connected;
  const bastionShown = !!bastion && (bastion.state !== "down" || !!bastion.problem);
  return (
    <>
      {(!live || bastionShown) && (
        <div className="flex shrink-0 flex-wrap items-center gap-x-4 gap-y-1 border-b px-4 py-2 text-meta whitespace-nowrap text-muted-foreground">
          {!live && <Connection page={page} link={link} tailnet={tailnet} />}
          {bastion && <BastionClock status={bastion} now={now} />}
        </div>
      )}
      <BastionPrompt />
    </>
  );
}
