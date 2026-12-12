import { CirclePause } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useDefaultLayout } from "react-resizable-panels";
import { Link } from "react-router";
import { ResizableHandle, ResizablePanel, ResizablePanelGroup } from "@/components/ui/resizable";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { cn } from "@/lib/utils";
import { type Answer, type Decision, type PlanTicket, type PlanView, planLooked, type Request, type Row, type Step, type TaskDetail } from "~/api/client";
import { keys } from "~/api/queries";
import { BarTarget } from "~/components/action/bar";
import { Grow } from "~/components/action/grow";
import { taskPath } from "~/components/home/home";
import { NeedsYou } from "~/components/home/HomeList";
import { PlanGlyph } from "~/components/home/TaskGlyph";
import { TypeIcon } from "~/components/icons";
import { openCards } from "~/components/queue/order";
import { RequestCard } from "~/components/requests/Card";
import { ErrorText } from "~/components/requests/common";
import type { OutputTarget } from "~/components/requests/Run";
import { Brief } from "~/components/task/Brief";
import { nextBy } from "~/components/task/brief";
import { dueLine, when } from "~/components/task/checks";
import { Close } from "~/components/task/Close";
import { planPending, stepCounts } from "~/components/task/plan";
import { cardLabels, Terminals, termTabs } from "~/components/task/TaskPane";
import type { TerminalState } from "~/components/terminal/useTerminal";
import { useFallbackKeys, useKeys } from "~/lib/keys";
import { age } from "~/lib/time";
import { DocList } from "~/review/DocList";
import { DocView } from "~/review/DocView";
import { Gallery } from "~/review/Gallery";
import { HiddenDocs } from "~/review/hide";
import { Links } from "~/components/task/Links";
import {
  boardLanes,
  checkCount,
  citedDecisions,
  grouped,
  groupNames,
  planTaskIds,
  readTicketsView,
  shipLine,
  steps,
  stepTotals,
  subPlans,
  type TicketsView,
  type Waiting,
  waitingOn,
  writeTicketsView,
} from "./planpage";
import { PlanChat } from "./PlanChat";
import { AutoMode, DecidedRows, Fold, PlanDoc, Ticket } from "./PlanDoc";
import { type Anchor, decidedSince, kindNames, type Looked, lookDue, lookShown, sinceLooked, sinceSummary, visitAnchor } from "./since";

interface Props {
  row: Row;
  rows: Row[];
  sent: ReadonlySet<string>;
  docId: string | null;
  detail: TaskDetail | null;
  // fetchedAt is when detail was fetched, which may be before this visit.
  fetchedAt: number;
  error: string | null;
  now: number;
  activeId: string | null;
  notice: string | null;
  term: TerminalState;
  onActivate: (requestId: string) => void;
  onAnswer: (request: Request, a: Answer) => Promise<void>;
  onDecided: (request: Request) => void;
  // onOpenTask shows a ticket's task on a run step's output, for a run that
  // is not the plan's own.
  onOpenTask: (taskId: string, target: OutputTarget) => void;
  onClosing: () => void;
}

const HANDLE = "after:w-2 hover:bg-ring focus-visible:ring-0 focus-visible:bg-ring";
const SECTION = "border-b px-6 pt-5 pb-6";
const link = "text-blue-600 underline-offset-2 hover:underline dark:text-blue-300";

// PlanPage is a plan's own page: its header and brief, the cards waiting on
// Ben across the plan and its tickets, what happened since he last looked,
// the tickets as a board or a list and the plan doc, beside the chat with
// the plan agent, its terminals (Details), or a plan doc when one is open.
export function PlanPage(props: Props) {
  const { row, detail, docId, term } = props;
  const loaded = detail?.task.id === row.id ? detail : null;
  const cols = useDefaultLayout({ id: "hopper-plan-split", storage: localStorage });
  const doc = docId && loaded ? loaded.docs.find((d) => d.id === docId) : undefined;
  const [details, setDetails] = useState(() => readDetails());
  const toggle = () => {
    setDetails(!details);
    writeDetails(!details);
  };
  useEffect(() => {
    if (term.output) setDetails(true);
  }, [term.output]);
  useFallbackKeys((e) => {
    if (e.key !== "i") return false;
    toggle();
    return true;
  });
  const anchor = usePlanLooked(row.id, loaded, props.fetchedAt);
  // A run's output shows in Details, so showing it opens Details.
  const shown: TerminalState = {
    ...term,
    showOutput: (t) => {
      setDetails(true);
      term.showOutput(t);
    },
    onExecuting: (t) => {
      setDetails(true);
      term.onExecuting(t);
    },
  };
  return (
    <ResizablePanelGroup orientation="horizontal" className="h-full min-w-0" defaultLayout={cols.defaultLayout} onLayoutChanged={cols.onLayoutChanged}>
      <ResizablePanel id="plan" defaultSize="62%" minSize="520px" className="flex min-h-0 flex-col">
        <PlanColumn {...props} term={shown} loaded={loaded} anchor={anchor} details={details} onDetails={toggle} />
      </ResizablePanel>
      <ResizableHandle className={HANDLE} />
      <ResizablePanel id="terminals" defaultSize="38%" minSize="320px" className="flex min-h-0 flex-col">
        {doc && loaded ? (
          <DocView key={doc.id} taskId={row.id} doc={doc} docs={loaded.docs} threads={loaded.threads ?? []} />
        ) : details ? (
          <Terminals row={row} loaded={loaded} term={term} tabs={termTabs(row, loaded)} />
        ) : (
          <PlanChat row={row} said={loaded ? (loaded.conversation ?? []) : null} now={props.now} />
        )}
      </ResizablePanel>
    </ResizablePanelGroup>
  );
}

const detailsKey = "hopper-plan-details";

// readDetails is whether Ben last left Details open on a plan page.
function readDetails(): boolean {
  try {
    return localStorage.getItem(detailsKey) === "open";
  } catch {
    return false;
  }
}

function writeDetails(open: boolean) {
  try {
    localStorage.setItem(detailsKey, open ? "open" : "closed");
  } catch {
    // The page works without it; Details just starts closed.
  }
}

// usePlanLooked records what the page showed Ben of the plan, and returns
// the visit's anchor: where Since you last looked starts, as the visit's
// first fresh snapshot had it, kept for the whole visit. Opening the page
// fetches the plan again, so a snapshot cached from an earlier visit never
// sets the anchor.
function usePlanLooked(planId: string, loaded: TaskDetail | null, fetchedAt: number): Anchor | null {
  const client = useQueryClient();
  const [openedAt] = useState(() => Date.now());
  const [anchor, setAnchor] = useState<Anchor | null>(null);
  const last = useRef<Looked | null>(null);
  const [visible, setVisible] = useState(() => typeof document === "undefined" || document.visibilityState === "visible");
  useEffect(() => {
    const on = () => setVisible(document.visibilityState === "visible");
    document.addEventListener("visibilitychange", on);
    return () => document.removeEventListener("visibilitychange", on);
  }, []);
  useEffect(() => {
    void client.invalidateQueries({ queryKey: keys.task(planId) });
  }, [client, planId]);
  const plan = loaded?.plan;
  useEffect(() => {
    setAnchor((a) => visitAnchor(a, plan, fetchedAt, openedAt));
  }, [plan, fetchedAt, openedAt]);
  // Effects run after the render, so by the time this one sees the anchor
  // the section has already shown what came after it.
  const ready = lookShown(anchor, fetchedAt, openedAt);
  useEffect(() => {
    if (!loaded || !plan || !ready) return;
    const shown = [...(plan.recent ?? []), ...(plan.decided ?? [])];
    const due = lookDue(loaded.seq, shown, last.current, Date.now(), visible);
    if (due === null) return;
    const post = () => {
      const before = last.current;
      last.current = { seq: loaded.seq, at: Date.now() };
      planLooked(planId, loaded.seq).catch(() => {
        last.current = before;
      });
    };
    if (due === 0) {
      post();
      return;
    }
    const timer = window.setTimeout(post, due);
    return () => window.clearTimeout(timer);
  }, [planId, loaded, plan, visible, ready]);
  return anchor;
}

interface ColumnProps extends Props {
  loaded: TaskDetail | null;
  anchor: Anchor | null;
  details: boolean;
  onDetails: () => void;
}

function PlanColumn({ row, rows, sent, detail, loaded, anchor, details, onDetails, error, now, activeId, notice, term, onActivate, onAnswer, onDecided, onOpenTask, onClosing }: ColumnProps) {
  const plan = loaded?.plan;
  const [bar, setBar] = useState<HTMLElement | null>(null);
  const [confirming, setConfirming] = useState(false);
  const tickets = plan?.tickets ?? [];
  const ids = useMemo(() => planTaskIds(row.id, plan), [row.id, plan]);
  const cards = useMemo(() => waitingOn(rows, ids, row.id, sent), [rows, ids, row.id, sent]);
  const active = cards.find((c) => c.request.id === activeId) ?? cards[0];
  const sections = useRef(new Map<string, HTMLElement>());
  useKeys((e) => {
    if (cards.length < 2 || (e.key !== "[" && e.key !== "]") || !active) return false;
    const next = cards[(cards.indexOf(active) + (e.key === "]" ? 1 : cards.length - 1)) % cards.length];
    onActivate(next.request.id);
    sections.current.get(next.request.id)?.scrollIntoView({ block: "nearest" });
    return true;
  });
  const open = !row.closed_at && row.stage !== "done";
  const closes = row.stage !== "closed";
  const closeShown = closes && cards.length === 0;
  const byId = useMemo(() => new Map(rows.map((r) => [r.id, r])), [rows]);
  const output = (w: Waiting) => (target: OutputTarget) => (w.row.id === row.id ? term.showOutput(target) : onOpenTask(w.row.id, target));
  const decisions = loaded?.brief?.decisions ?? [];
  const activeCited = active ? citedDecisions(active.request, decisions) : [];
  return (
    <BarTarget.Provider value={bar}>
      <div className="no-scrollbar flex min-h-0 flex-1 flex-col overflow-y-auto">
        <Header row={row} plan={plan} tickets={tickets} now={now} open={open} error={error} details={details} onDetails={onDetails} />
        {loaded && (
          <div className={cn(SECTION, "empty:hidden")}>
            <Brief taskId={row.id} row={row} now={now} brief={loaded.brief} todos={loaded.todos ?? []} clips={loaded.clips ?? []} open={!row.closed_at} shown={new Set()} />
          </div>
        )}
        {cards.length > 0 && (
          <section className={SECTION}>
            <h3 className="mb-3 flex items-center gap-2 text-body font-medium">
              Waiting on you <span className="text-meta text-muted-foreground tabular-nums">{cards.length}</span>
            </h3>
            <div className="grid gap-5">
              {grouped(cards).map((g) => (
                <div key={g.group}>
                  <h4 className="mb-1.5 text-meta text-muted-foreground">{groupNames[g.group]}</h4>
                  <div className="grid gap-2">
                    {g.cards.map((w) => (
                      <WaitingCard
                        key={w.request.id}
                        w={w}
                        planId={row.id}
                        decisions={decisions}
                        active={w === active}
                        many={cards.length > 1}
                        now={now}
                        sectionRef={(el) => {
                          if (el) sections.current.set(w.request.id, el);
                          else sections.current.delete(w.request.id);
                        }}
                        onActivate={() => onActivate(w.request.id)}
                        onAnswer={onAnswer}
                        onExecuting={w.row.id === row.id ? term.onExecuting : () => {}}
                        onOpen={output(w)}
                        onDecided={() => onDecided(w.request)}
                      />
                    ))}
                  </div>
                </div>
              ))}
            </div>
          </section>
        )}
        {plan && anchor && <SinceLooked plan={plan} anchor={anchor} now={now} />}
        {plan && tickets.length > 0 && <Tickets tickets={tickets} byId={byId} sent={sent} now={now} />}
        {plan && (
          <div className={SECTION}>
            <PlanDoc taskId={row.id} plan={plan} docs={loaded?.docs ?? []} now={now} />
          </div>
        )}
        {loaded && (
          <div className="px-6 pt-5 pb-6 empty:hidden">
            <Links taskId={row.id} links={loaded.links ?? []} oKey={cards.length === 0} />
            <Gallery taskId={row.id} docs={loaded.docs ?? []} threads={loaded.threads ?? []} />
            <DocList taskId={row.id} docs={loaded.docs ?? []} threads={loaded.threads ?? []} />
            <HiddenDocs taskId={row.id} docs={loaded.docs ?? []} />
          </div>
        )}
        <div className="sticky bottom-0 z-10 mt-auto flex shrink-0 flex-col bg-background">
          {(cards.length > 0 || closeShown || notice !== null) && (
            <div className="shrink-0 border-t bg-gray-50 dark:bg-[color-mix(in_srgb,white_3%,var(--color-background))]">
              <Grow className="px-6 py-3.5">
                {notice && <ErrorText className="mt-0 mb-2">Not sent: {notice}</ErrorText>}
                {active && !confirming && (
                  <p className="mb-2 flex items-center gap-2 text-meta text-muted-foreground">
                    <TypeIcon type={active.request.type} className="size-3.5" />
                    {cardLabels[active.request.type] ?? active.request.type} · {where(active, row.id)}
                    {cards.length > 1 && <span className="ml-auto">{cards.indexOf(active) + 1} of {cards.length}; [ and ] switch</span>}
                  </p>
                )}
                {active && !confirming && activeCited.length > 0 && <Cited decisions={activeCited} className="mb-2.5" />}
                {closes && (
                  <div className={cn(cards.length > 0 && "empty:hidden mb-2.5")}>
                    <Close key={row.id} row={row} detail={detail?.task.id === row.id ? detail : null} shown={closeShown} yieldD={active?.request.type === "run"} onClosing={onClosing} onConfirming={setConfirming} />
                  </div>
                )}
                <div ref={setBar} className={cn(confirming && "hidden")} />
              </Grow>
            </div>
          )}
        </div>
      </div>
    </BarTarget.Provider>
  );
}

// where names the task a card is on: the plan, or its ticket.
function where(w: Waiting, planId: string): string {
  return w.row.id === planId ? "the plan" : w.row.ticket || w.row.title;
}

// Header is the plan's ticket and title, its counts by step and its auto
// mode.
function Header({ row, plan, tickets, now, open, error, details, onDetails }: { row: Row; plan: PlanView | undefined; tickets: PlanTicket[]; now: number; open: boolean; error: string | null; details: boolean; onDetails: () => void }) {
  const totals = stepTotals(tickets);
  const byStep = steps.filter((s) => totals[s] > 0).map((step) => ({ step, count: totals[step] }));
  const counts = [stepCounts(byStep), planPending(tickets, now)].filter(Boolean).join(" · ");
  return (
    <div className="border-b px-6 pt-5 pb-4">
      <div className="flex min-w-0 items-start gap-3">
        <h2 className="min-w-0 flex-1 text-heading font-medium text-blue-800 [overflow-wrap:anywhere] dark:text-white">{row.title}</h2>
        {plan && open && (
          <div className="shrink-0">
            <AutoMode taskId={row.id} on={plan.auto} short />
          </div>
        )}
        <button
          type="button"
          aria-pressed={details}
          onClick={onDetails}
          className="-mr-1.5 flex shrink-0 items-center gap-1.5 rounded px-1.5 py-1 text-note text-muted-foreground hover:bg-gray-100 hover:text-foreground aria-pressed:text-foreground dark:hover:bg-white/[0.06]"
        >
          Details <kbd className="text-mini text-muted-foreground">i</kbd>
        </button>
      </div>
      <div className="mt-1.5 flex min-w-0 flex-wrap items-baseline gap-x-2 text-note text-muted-foreground">
        {row.ticket && <span className="shrink-0 tabular-nums">{row.ticket}</span>}
        {counts && <span className="tabular-nums">{counts}</span>}
        {!counts && row.stage && <span>{row.stage}</span>}
      </div>
      {error && <ErrorText>{error}</ErrorText>}
    </div>
  );
}

interface CardProps {
  w: Waiting;
  planId: string;
  decisions: Decision[];
  active: boolean;
  many: boolean;
  now: number;
  sectionRef: (el: HTMLElement | null) => void;
  onActivate: () => void;
  onAnswer: (request: Request, a: Answer) => Promise<void>;
  onExecuting: (target: OutputTarget) => void;
  onOpen: (target: OutputTarget) => void;
  onDecided: () => void;
}

// WaitingCard is one card waiting on Ben: the ticket it is on, the card,
// whose actions are in the bar while it is active, and the plan's decisions
// it cites beside it.
function WaitingCard({ w, planId, decisions, active, many, now, sectionRef, onActivate, onAnswer, onExecuting, onOpen, onDecided }: CardProps) {
  const r = w.request;
  const cited = citedDecisions(r, decisions);
  const inBar = active && r.type === "question";
  return (
    <section
      ref={sectionRef}
      aria-current={(many && active) || undefined}
      onClick={onActivate}
      className={cn(
        "grid gap-x-5 gap-y-2 rounded-lg border px-4 py-3",
        cited.length > 0 && "md:grid-cols-[minmax(0,1fr)_minmax(10rem,16rem)]",
        many && active && "shadow-[inset_2px_0_0_var(--color-blue-500)]",
      )}
    >
      <div className="min-w-0">
        <p className="mb-2 flex min-w-0 items-center gap-2 text-meta text-muted-foreground">
          <TypeIcon type={r.type} className="size-3.5 shrink-0" />
          <span className="shrink-0">{cardLabels[r.type] ?? r.type}</span>
          <span>·</span>
          {w.row.id === planId ? (
            <span className="shrink-0">the plan</span>
          ) : (
            <Link to={`/tasks/${encodeURIComponent(w.row.id)}`} onClick={(e) => e.stopPropagation()} className={cn("shrink-0 tabular-nums", link)}>
              {w.row.ticket || w.row.title}
            </Link>
          )}
          <span className="min-w-0 truncate">{w.row.id === planId ? "" : w.row.title}</span>
          <span className="ml-auto shrink-0 tabular-nums">{age(r.created_at, now)}</span>
        </p>
        {inBar && <p className="text-note text-muted-foreground">Answering below.</p>}
        <RequestCard request={r} active={active} pr={w.row.pr} onAnswer={onAnswer} onExecuting={onExecuting} onOpen={onOpen} onDecided={onDecided} onApproved={onDecided} />
      </div>
      {cited.length > 0 && <Cited decisions={cited} className="border-t pt-2 md:border-t-0 md:border-l md:pt-0 md:pl-4" />}
    </section>
  );
}

// Cited is the plan's decisions a card cites, beside it, and in the bar
// over the active card's actions.
function Cited({ decisions, className }: { decisions: Decision[]; className?: string }) {
  return (
    <ul className={cn("grid content-start gap-1 text-meta text-muted-foreground", className)}>
      {decisions.map((d) => (
        <li key={d.id} className="[overflow-wrap:anywhere]">
          <span className="font-medium text-foreground tabular-nums">{d.id}</span> {d.text}
        </li>
      ))}
    </ul>
  );
}

// SinceLooked is what happened to the plan's tickets after the visit's
// anchor, by kind, and what hopper decided for Ben since, which opens in
// place.
function SinceLooked({ plan, anchor, now }: { plan: PlanView; anchor: Anchor; now: number }) {
  const groups = sinceLooked(plan.recent, anchor);
  const decided = decidedSince(plan.decided, anchor);
  const since = anchor.at ? when(anchor.at, now) : "";
  const summary = sinceSummary(groups, decided.length);
  return (
    <section className={SECTION}>
      <h3 className="mb-1 flex items-baseline gap-2 text-body font-medium">
        Since you last looked {since && <span className="text-meta font-normal text-muted-foreground">{since}</span>}
      </h3>
      {!summary ? (
        <p className="text-note text-muted-foreground">{since ? `Nothing new since ${since}.` : "Nothing in the last two weeks."}</p>
      ) : (
        <>
          <p className="mb-3 text-note text-muted-foreground">{summary}</p>
          <div className="grid gap-3">
            {groups.map((g) => (
              <div key={g.kind}>
                <h4 className="mb-1 text-meta text-muted-foreground">
                  {kindNames[g.kind]} <span className="tabular-nums">{g.events.length}</span>
                </h4>
                <ul className="grid gap-1 text-note">
                  {g.events.map((e) => (
                    <li key={e.seq} className="flex min-w-0 items-baseline gap-2">
                      <Link to={`/tasks/${encodeURIComponent(e.task_id)}`} className={cn("shrink-0 tabular-nums", link)}>
                        {e.ticket || e.task_id}
                      </Link>
                      <span className={cn("min-w-0 truncate", g.kind === "failed" && "text-red-600 dark:text-red-400")} title={e.text}>
                        {e.text}
                      </span>
                      <span className="ml-auto shrink-0 text-meta text-muted-foreground tabular-nums">{age(e.at, now)}</span>
                    </li>
                  ))}
                </ul>
              </div>
            ))}
            {decided.length > 0 && (
              <Fold label="Decided for you" count={decided.length} startOpen={false}>
                <DecidedRows rows={decided} now={now} />
              </Fold>
            )}
          </div>
        </>
      )}
    </section>
  );
}

// Tickets is the plan's tickets as a board by step or as a list, as Ben last
// chose.
function Tickets({ tickets, byId, sent, now }: { tickets: PlanTicket[]; byId: Map<string, Row>; sent: ReadonlySet<string>; now: number }) {
  const [view, setView] = useState<TicketsView>(() => readTicketsView(typeof localStorage === "undefined" ? undefined : localStorage));
  const choose = (v: string) => {
    const next = v === "list" ? "list" : "board";
    setView(next);
    writeTicketsView(localStorage, next);
  };
  const pending = planPending(tickets, now);
  return (
    <section className={SECTION}>
      <div className="mb-3 flex min-w-0 items-center gap-3">
        <h3 className="text-body font-medium">Tickets</h3>
        {pending && <span className="text-meta text-muted-foreground">{pending}</span>}
        <Tabs value={view} onValueChange={choose} className="ml-auto">
          <TabsList className="h-8">
            <TabsTrigger value="board">Board</TabsTrigger>
            <TabsTrigger value="list">List</TabsTrigger>
          </TabsList>
        </Tabs>
      </div>
      {view === "board" ? (
        <Board tickets={tickets} byId={byId} sent={sent} now={now} />
      ) : (
        <ul className="grid gap-2.5 text-note">
          {tickets.map((t) => (
            <Ticket key={t.identifier} t={t} now={now} />
          ))}
        </ul>
      )}
    </section>
  );
}

const stepNames: Record<Step, string> = { todo: "Todo", coding: "Coding", shipping: "Shipping", validating: "Validating", done: "Done" };

// Board is the tickets in five columns by step, in the plan's order, with a
// lane per repo when the plan spans more than one.
function Board({ tickets, byId, sent, now }: { tickets: PlanTicket[]; byId: Map<string, Row>; sent: ReadonlySet<string>; now: number }) {
  const lanes = boardLanes(tickets);
  const totals = stepTotals(tickets);
  return (
    <div className="overflow-x-auto">
      <div className="grid min-w-[44rem] grid-cols-5 gap-2">
        {steps.map((s) => (
          <div key={s} className="flex items-baseline gap-1.5 px-1 text-meta text-muted-foreground">
            {stepNames[s]} <span className="tabular-nums">{totals[s]}</span>
          </div>
        ))}
        {lanes.map((lane) => (
          <Lane key={lane.repo} repo={lane.repo} columns={lane.columns} byId={byId} sent={sent} now={now} />
        ))}
        {subPlans(tickets).map((t) => (
          <SubPlan key={t.identifier} t={t} row={t.task_id ? byId.get(t.task_id) : undefined} sent={sent} />
        ))}
      </div>
    </div>
  );
}

function Lane({ repo, columns, byId, sent, now }: { repo: string; columns: Record<Step, PlanTicket[]>; byId: Map<string, Row>; sent: ReadonlySet<string>; now: number }) {
  return (
    <>
      {repo && <div className="col-span-5 mt-2 px-1 text-meta font-medium text-muted-foreground">{repo}</div>}
      {steps.map((s) => (
        <div key={s} className="grid min-h-16 content-start gap-1.5 rounded-lg bg-gray-50 p-1.5 dark:bg-white/[0.03]">
          {columns[s].map((t) => (
            <BoardTicket key={t.identifier} t={t} row={t.task_id ? byId.get(t.task_id) : undefined} sent={sent} now={now} />
          ))}
        </div>
      ))}
    </>
  );
}

// SubPlan is a plan filed under this plan's ticket: one row across the
// board that opens its own page, where its cards wait.
function SubPlan({ t, row, sent }: { t: PlanTicket; row: Row | undefined; sent: ReadonlySet<string> }) {
  const cards = row ? openCards(row, sent).length : 0;
  const box = "col-span-5 flex min-w-0 items-center gap-2 rounded-md border bg-background px-2.5 py-1.5 text-note shadow-xs";
  const body = (
    <>
      <PlanGlyph />
      <span className="shrink-0 text-meta text-muted-foreground tabular-nums">{t.identifier}</span>
      <span className="min-w-0 flex-1 truncate">{t.title}</span>
      {cards > 0 && <NeedsYou count={cards} />}
      <span className="shrink-0 text-meta text-muted-foreground">{t.closed ? "Done" : "Sub-plan"}</span>
    </>
  );
  if (!t.task_id) return <div className={box}>{body}</div>;
  return (
    <Link to={taskPath(encodeURIComponent(t.task_id), true)} className={cn(box, "hover:border-gray-300 dark:hover:border-white/20")}>
      {body}
    </Link>
  );
}

// BoardTicket is a ticket on the board: what it is, whether it waits on Ben,
// and the one line of where its work is that its step calls for.
function BoardTicket({ t, row, sent, now }: { t: PlanTicket; row: Row | undefined; sent: ReadonlySet<string>; now: number }) {
  const step = t.step ?? "todo";
  const cards = row ? openCards(row, sent).length : 0;
  const blocked = step === "todo" && t.blocked_by.length > 0;
  const lines = [
    blocked ? `Blocked by ${t.blocked_by.join(", ")}` : "",
    step === "shipping" ? shipLine(t) : "",
    checkCount(t.check_states),
    step === "done" ? dueLine(t.pending_checks ?? [], now) : "",
  ].filter(Boolean);
  const by = row && step !== "done" && !row.closed_at && !blocked ? nextBy(row) : "";
  const body = (
    <>
      <div className="flex min-w-0 items-center gap-1.5 text-meta text-muted-foreground">
        <span className="whitespace-nowrap tabular-nums">{t.identifier}</span>
        {t.pause_reason && <CirclePause className="size-3 shrink-0 text-amber-600 dark:text-amber-400" aria-label="Paused" />}
        {cards > 0 && <span className="ml-auto size-1.5 shrink-0 rounded-full bg-orange-600 dark:bg-orange-400" role="img" aria-label={`${cards} waiting on you`} title={`${cards} waiting on you`} />}
      </div>
      <p className="line-clamp-2 text-note [overflow-wrap:anywhere]">{t.title}</p>
      {lines.length > 0 && <p className="text-mini text-muted-foreground [overflow-wrap:anywhere]">{lines.join(" · ")}</p>}
      {by && <p className={cn("text-mini", by === "You" ? "text-orange-600 dark:text-orange-400" : "text-muted-foreground")}>Next: {by}</p>}
    </>
  );
  const box = "grid gap-0.5 rounded-md border bg-background px-2 py-1.5 text-left shadow-xs";
  if (t.task_id) {
    return (
      <Link to={`/tasks/${encodeURIComponent(t.task_id)}`} className={cn(box, "hover:border-gray-300 dark:hover:border-white/20")}>
        {body}
      </Link>
    );
  }
  if (t.url) {
    return (
      <a href={t.url} target="_blank" rel="noreferrer" className={cn(box, "hover:border-gray-300 dark:hover:border-white/20")}>
        {body}
      </a>
    );
  }
  return <div className={box}>{body}</div>;
}
