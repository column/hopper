import { useLive } from "~/api/live";
import { BastionClock } from "~/components/status/Bastion";
import { Connection, SwitchModeToggle } from "~/components/status/Tailnet";

// Header is the thin strip over the panes: the name, and the laptop's state.
export function Header({ now }: { now: number }) {
  const { pageLive, link, tailnet, bastion } = useLive();
  return (
    <header className="flex h-9 shrink-0 items-center justify-between gap-6 border-b px-4">
      <h1 className="text-[13px] font-medium tracking-[-0.01em] text-blue-800 dark:text-white">hopper</h1>
      <div className="flex items-center gap-4 text-[12px] whitespace-nowrap text-muted-foreground">
        {bastion && <BastionClock status={bastion} now={now} />}
        <SwitchModeToggle view={tailnet} />
        <Connection pageLive={pageLive} link={link} tailnet={tailnet} />
      </div>
    </header>
  );
}
