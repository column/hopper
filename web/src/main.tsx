import { StrictMode, useCallback, useEffect, useRef, useState } from "react";
import { createRoot } from "react-dom/client";
import {
  type Answer,
  ApiError,
  answer,
  type BastionStatus,
  getBastion,
  getTask,
  getView,
  type Link,
  listRuns,
  type Request,
  type RunSummary,
  subscribe,
  type TailnetView,
  type TaskDetail,
  type View,
} from "./api";
import { BastionCard, BastionClock } from "./Bastion";
import { useKeys } from "./keys";
import { Queue } from "./queue/Queue";
import { Connection, offHome, SwitchModeToggle, TailnetNotice } from "./tailnet/Tailnet";
import { Task } from "./task/Task";
import "./style.css";

type Route = { page: "queue" } | { page: "task"; id: string };

function readRoute(): Route {
  const m = /^#\/task\/(.+)$/.exec(location.hash);
  return m ? { page: "task", id: decodeURIComponent(m[1]) } : { page: "queue" };
}

function go(route: Route) {
  location.hash = route.page === "task" ? `#/task/${encodeURIComponent(route.id)}` : "#/";
}

const refreshDelay = 50;
const refreshMaxDelay = 250;
const ageTick = 30_000;

function App() {
  const [route, setRoute] = useState<Route>(readRoute);
  const [view, setView] = useState<View | null>(null);
  const [detail, setDetail] = useState<TaskDetail | null>(null);
  const [loadError, setLoadError] = useState<ApiError | null>(null);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [pageLive, setPageLive] = useState(true);
  const [link, setLink] = useState<Link>({ connected: false });
  const [tailnet, setTailnet] = useState<TailnetView | null>(null);
  const [now, setNow] = useState(Date.now);
  const [bastion, setBastion] = useState<BastionStatus | null>(null);
  const [runs, setRuns] = useState<RunSummary[]>([]);
  const [runsTick, setRunsTick] = useState(0);
  const answeredTask = useRef<string | null>(null);
  const selectedRef = useRef(selectedId);
  selectedRef.current = selectedId;
  const routeRef = useRef(route);
  const routeVersion = useRef(0);
  const inFlight = useRef(false);
  const dirty = useRef(false);

  // One snapshot request at a time: a change that arrives meanwhile marks the
  // data dirty, and the loop fetches again once the current reply is shown.
  // A reply for a route the page has since left is dropped.
  const refresh = useCallback(async () => {
    if (inFlight.current) {
      dirty.current = true;
      return;
    }
    inFlight.current = true;
    try {
      do {
        dirty.current = false;
        await load(routeRef.current, routeVersion.current);
      } while (dirty.current);
    } finally {
      inFlight.current = false;
    }
  }, []);

  const load = async (r: Route, version: number) => {
    const current = () => version === routeVersion.current;
    listRuns().then(setRuns, () => setRuns([]));
    try {
      if (r.page === "queue") {
        const v = await getView();
        if (!current()) return;
        const answered = answeredTask.current;
        answeredTask.current = null;
        setView(v);
        setSelectedId(chooseRow(v, selectedRef.current, answered));
      } else {
        const d = await getTask(r.id);
        if (!current()) return;
        setDetail(d);
      }
      setLoadError(null);
    } catch (e) {
      if (!current()) return;
      setLoadError(e instanceof ApiError ? e : new ApiError(0, "error", String(e)));
    }
  };

  useEffect(() => {
    const onHash = () => {
      const r = readRoute();
      routeRef.current = r;
      routeVersion.current++;
      setRoute(r);
      if (r.page === "task") setDetail(null);
      void refresh();
    };
    window.addEventListener("hashchange", onHash);
    void refresh();
    return () => window.removeEventListener("hashchange", onHash);
  }, [refresh]);

  useEffect(() => {
    let timer: number | undefined;
    let firstChange = 0;
    const soon = () => {
      const now = Date.now();
      if (timer === undefined) firstChange = now;
      else if (now - firstChange >= refreshMaxDelay) return;
      clearTimeout(timer);
      timer = window.setTimeout(() => {
        timer = undefined;
        void refresh();
      }, refreshDelay);
    };
    const unsubscribe = subscribe({
      open: () => {
        setPageLive(true);
        getBastion().then(setBastion, () => setBastion(null));
        setRunsTick((n) => n + 1);
        soon();
      },
      closed: () => setPageLive(false),
      link: (l) => {
        setLink(l);
        if (l.connected) soon();
      },
      change: soon,
      // Whether a bastion run can be approved depends on the bastion's state.
      bastion: (b) => {
        setBastion(b);
        setRunsTick((n) => n + 1);
        soon();
      },
      runs: () => {
        setRunsTick((n) => n + 1);
        soon();
      },
      // A run waiting for its tailnet says why in its status.
      tailnet: (t) => {
        setTailnet(t);
        setRunsTick((n) => n + 1);
      },
    });
    return () => {
      clearTimeout(timer);
      unsubscribe();
    };
  }, [refresh]);

  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), ageTick);
    return () => clearInterval(t);
  }, []);

  useKeys((e) => {
    const showingTask = route.page === "task" && detail?.task.id === route.id;
    if (route.page === "task" && !showingTask && e.key === "Escape") {
      go({ page: "queue" });
      return true;
    }
    return false;
  });

  const onAnswer = async (req: Request, a: Answer) => {
    await answer(req.id, a);
    const d = await getTask(req.task_id);
    if (routeRef.current.page !== "task" || routeRef.current.id !== req.task_id) return;
    if (d.task.requests.length > 0) {
      setDetail(d);
      return;
    }
    answeredTask.current = req.task_id;
    go({ page: "queue" });
  };

  return (
    <div className={route.page === "task" ? "app wide" : "app"}>
      <header className="bar">
        <span className="brand">hopper</span>
        <span className="bar-right">
          {bastion && <BastionClock status={bastion} now={now} />}
          <SwitchModeToggle view={tailnet} />
          <Connection pageLive={pageLive} link={link} tailnet={tailnet} />
        </span>
      </header>
      <TailnetNotice view={tailnet} />
      <main>
        {bastion && <BastionCard status={bastion} runs={runs} now={now} />}
        {loadError && <p className="error">{describe(loadError, tailnet)}</p>}
        {route.page === "queue"
          ? view && (
              <>
                <Queue
                  rows={view.rows}
                  selectedId={selectedId}
                  now={now}
                  onSelect={setSelectedId}
                  onOpen={(id) => {
                    setSelectedId(id);
                    go({ page: "task", id });
                  }}
                />
                {view.rows.length > 0 && <p className="hint">j/k move · enter open</p>}
              </>
            )
          : detail &&
            detail.task.id === route.id && (
              <Task detail={detail} now={now} runsTick={runsTick} onBack={() => go({ page: "queue" })} onAnswer={onAnswer} />
            )}
      </main>
    </div>
  );
}

// After an answer the selection moves to the next task that needs Ben; the
// answered one may still read "needs you" until its session picks the answer up.
function chooseRow(v: View, current: string | null, answered: string | null): string | null {
  if (answered) {
    const next = v.rows.find((r) => r.state === "needs you" && r.id !== answered);
    return (next ?? v.rows[0])?.id ?? null;
  }
  if (current && v.rows.some((r) => r.id === current)) return current;
  return v.rows[0]?.id ?? null;
}

function describe(e: ApiError, tailnet: TailnetView | null): string {
  if (e.status === 401) return "Open this page from `hopper up`.";
  if (e.code === "unavailable" && offHome(tailnet)) {
    return `The daemon is on ${tailnet.home} and the laptop is on ${tailnet.current}, so the queue cannot load. It comes back, with any results, once the laptop is on ${tailnet.home} again.`;
  }
  if (e.code === "not_found") return "This task is gone. Esc goes back to the queue.";
  return e.message;
}

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <App />
  </StrictMode>,
);
