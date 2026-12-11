import { useLive } from "~/api/live";
import { BastionClock } from "~/components/status/Bastion";
import { Connection, SwitchModeToggle } from "~/components/status/Tailnet";

// LOGO is a grain hopper with tasks falling through it. It stands in for the
// name, which the window's own title already shows.
const LOGO = String.raw`\ o . o /
 \ . o /
  \_o_/`;

// Header is the thin strip over the panes: the logo, and the laptop's state.
export function Header({ now }: { now: number }) {
  const { page, link, tailnet, bastion } = useLive();
  return (
    <header className="flex h-9 shrink-0 items-center justify-between gap-6 border-b px-4">
      <h1 aria-label="hopper" title="hopper">
        <pre aria-hidden className="font-mono text-[10px] leading-[9px] font-bold text-blue-800 select-none dark:text-white">
          {LOGO}
        </pre>
      </h1>
      <div className="flex items-center gap-4 text-[12px] whitespace-nowrap text-muted-foreground">
        {bastion && <BastionClock status={bastion} now={now} />}
        <SwitchModeToggle view={tailnet} />
        <Connection page={page} link={link} tailnet={tailnet} />
      </div>
    </header>
  );
}
