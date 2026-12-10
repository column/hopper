import { type QueryClient, type QueryKey, useQueryClient } from "@tanstack/react-query";
import { createContext, type ReactNode, useContext, useEffect, useState } from "react";
import { type BastionStatus, getBastion, type Link, type PageLink, type PageUpdate, subscribe, type TailnetView } from "./client";
import { keys } from "./queries";

// Changes arrive in bursts; one refresh follows the burst, and a long burst
// still refreshes at least this often.
const refreshDelay = 50;
const refreshMaxDelay = 250;

export interface Live {
  page: PageLink;
  link: Link;
  tailnet: TailnetView | null;
  bastion: BastionStatus | null;
  // update is a daemon build hopper up has not caught up with, if any.
  update: PageUpdate | null;
}

const LiveContext = createContext<Live>({ page: "live", link: { connected: false }, tailnet: null, bastion: null, update: null });

export function useLive(): Live {
  return useContext(LiveContext);
}

// An invalidation joins a first fetch still in flight, which may predate the
// change, so that query is fetched once more after it lands.
function refetch(client: QueryClient, queryKey: QueryKey) {
  const first = client.getQueryCache().findAll({ queryKey }).some((q) => q.state.data === undefined && q.state.fetchStatus === "fetching");
  void client.invalidateQueries({ queryKey }).then(() => {
    if (first) void client.invalidateQueries({ queryKey });
  });
}

// LiveProvider follows hopper up's event stream: it holds what the stream
// pushes and refreshes the queries a change touches.
export function LiveProvider({ children }: { children: ReactNode }) {
  const client = useQueryClient();
  const [live, setLive] = useState<Live>({ page: "live", link: { connected: false }, tailnet: null, bastion: null, update: null });

  useEffect(() => {
    const update = (patch: Partial<Live>) => setLive((l) => ({ ...l, ...patch }));
    const refreshRuns = () => refetch(client, keys.runs);
    let timer: number | undefined;
    let firstChange = 0;
    const refreshSoon = () => {
      const now = Date.now();
      if (timer === undefined) firstChange = now;
      else if (now - firstChange >= refreshMaxDelay) return;
      clearTimeout(timer);
      timer = window.setTimeout(() => {
        timer = undefined;
        refetch(client, keys.view);
        refetch(client, keys.tasks);
        refetch(client, keys.runs);
        refetch(client, keys.parents);
      }, refreshDelay);
    };
    const unsubscribe = subscribe({
      open: () => {
        update({ page: "live" });
        getBastion().then(
          (bastion) => update({ bastion }),
          () => update({ bastion: null }),
        );
        refreshRuns();
        refetch(client, keys.runGrants);
        refreshSoon();
      },
      closed: (page) => update({ page }),
      link: (link) => {
        update({ link });
        if (link.connected) refreshSoon();
      },
      change: refreshSoon,
      bastion: (bastion) => {
        update({ bastion });
        refreshRuns();
        refreshSoon();
      },
      runs: () => {
        refreshRuns();
        refreshSoon();
      },
      update: (u) => update({ update: u.commit ? u : null }),
      tailnet: (tailnet) => {
        update({ tailnet });
        refreshRuns();
      },
      runGrants: () => {
        refetch(client, keys.runGrants);
        refreshRuns();
        refreshSoon();
      },
    });
    return () => {
      clearTimeout(timer);
      unsubscribe();
    };
  }, [client]);

  return <LiveContext.Provider value={live}>{children}</LiveContext.Provider>;
}
