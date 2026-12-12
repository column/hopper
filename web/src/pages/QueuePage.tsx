import { type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import { useDefaultLayout } from "react-resizable-panels";
import { useNavigate, useParams } from "react-router";
import { ResizableHandle, ResizablePanel, ResizablePanelGroup } from "@/components/ui/resizable";
import { type Answer, type ApiError, type Request, sendPageNote, type TailnetView } from "~/api/client";
import { useLive } from "~/api/live";
import { useAnswer, useTask, useView } from "~/api/queries";
import { Mark } from "~/components/layout/Mark";
import { LaterPane } from "~/chat/LaterPane";
import { NewChatForm } from "~/chat/NewChatForm";
import { NewPlanForm } from "~/chat/NewPlanForm";
import { ParentForm } from "~/chat/ParentForm";
import { QueueActions } from "~/chat/QueueActions";
import { QuickTaskForm } from "~/chat/QuickTaskForm";
import { noCardNote, noteKey } from "~/components/queue/nocard";
import { openCards, orderTasks, parentsOf } from "~/components/queue/order";
import { homeOf, nextNeedsYouItem, nextToAnswer, planOf, type RailItem, railItems, taskPath, upPath } from "~/components/home/home";
import { HomeList } from "~/components/home/HomeList";
import { RailList } from "~/components/home/RailList";
import { Appear } from "~/components/action/grow";
import { ErrorText } from "~/components/requests/common";
import { SettingsPane } from "~/components/settings/SettingsPane";
import { GrantsStrip } from "~/components/status/Grants";
import { QueueStatus } from "~/components/status/QueueStatus";
import { offHome, TailnetNotice } from "~/components/status/Tailnet";
import { UpdateNotice } from "~/components/status/Update";
import { PlanPage } from "~/components/plan/PlanPage";
import { TaskPane } from "~/components/task/TaskPane";
import { useTerminal } from "~/components/terminal/useTerminal";
import { showBadge } from "~/lib/badge";
import { useFallbackKeys } from "~/lib/keys";
import { CritView } from "~/review/CritView";
import { shownTask } from "./followed";

const ageTick = 30_000;
// noted holds the no-card notes already sent while the page is open.
const noted = new Set<string>();
const PANE = "flex min-h-0 flex-col";
const HANDLE = "after:w-2 hover:bg-ring focus-visible:ring-0 focus-visible:bg-ring";

function useNow(): number {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), ageTick);
    return () => clearInterval(t);
  }, []);
  return now;
}

// QueuePage is the whole page. Home (no task) lists the plans in flight and
// the tasks and chats, full width. A plan or task shows beside the rail of
// the same list, the plan Ben is on open to its tickets. In review, Crit
// takes everything right of the rail.
export function QueuePage({ review = false, plan = false }: { review?: boolean; plan?: boolean }) {
  const { taskId, docId } = useParams();
  const navigate = useNavigate();
  const now = useNow();
  const { tailnet } = useLive();
  const view = useView();
  const detail = useTask(taskId);
  const send = useAnswer();
  const term = useTerminal(taskId);
  const layout = useDefaultLayout({ id: "hopper-queue-split", storage: localStorage });
  const [sent, setSent] = useState<ReadonlySet<string>>(new Set());
  const [activeId, setActiveId] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [watched, setWatched] = useState<Request | null>(null);
  // composing is the pane open in place of the task: a new chat or task, the
  // settings, parents, or the tickets scheduled for later.
  const [composing, setComposing] = useState<"chat" | "task" | "plan" | "parent" | "later" | "settings" | null>(null);
  // movedTo is the task the page moved to by itself, which fades in.
  const [movedTo, setMovedTo] = useState<string | null>(null);

  const parents = useMemo(() => parentsOf(view.data), [view.data]);
  const tasks = useMemo(() => orderTasks(view.data?.rows ?? [], parents), [view.data, parents]);
  const laters = view.data?.laters ?? [];
  const waiting = view.data ? tasks.filter((t) => t.state === "needs you").length : null;
  useEffect(() => {
    if (waiting !== null) void showBadge(navigator, waiting);
  }, [waiting]);
  const home = useMemo(() => homeOf(view.data, sent, parents), [view.data, sent, parents]);
  const rows = view.data?.rows ?? [];
  const isPlan = (id: string) => home.plans.some((p) => p.task_id === id) || rows.some((r) => r.id === id && r.kind === "plan");
  const lastIndex = useRef(0);
  const closedNext = useRef<string | null>(null);
  const queued = tasks.find((t) => t.id === taskId) ?? null;
  // seen says whether the selected task has been in the queue since it was
  // selected: one that leaves it was closed or settled while Ben watched,
  // and the selection moves on. Selecting it again later starts afresh.
  const seen = useRef<{ id?: string; queued: boolean }>({ queued: false });
  if (seen.current.id !== taskId) seen.current = { id: taskId, queued: false };
  if (queued) seen.current.queued = true;
  const { row, hold } = shownTask(queued, seen.current.queued, taskId, { task: detail.data?.task, pending: detail.isPending });
  const cards = row ? openCards(row, sent) : [];
  const expanded = planOf(home.plans, taskId, row)?.task_id ?? (plan ? taskId : undefined) ?? null;
  const items = useMemo(() => railItems(home, view.data?.rows ?? [], expanded), [home, view.data, expanded]);
  const select = (id: string) => {
    setActiveId(null);
    setWatched(null);
    setNotice(null);
    navigate(taskPath(id, isPlan(id)), { replace: true });
  };
  const selectItem = (item: RailItem) => pick(item.id);
  // pick is Ben choosing a task, which closes a form; the selection moving on
  // by itself leaves a draft alone.
  const pick = (id: string) => {
    setComposing(null);
    closedNext.current = null;
    setMovedTo(null);
    select(id);
  };

  // A plan has its own route: an old /tasks link to one moves there, and a
  // /plans link to a task or chat moves back.
  useEffect(() => {
    if (!row || row.id !== taskId || (row.kind === "plan") === plan) return;
    const doc = docId ? `/docs/${docId}` : "";
    navigate(`${taskPath(row.id, row.kind === "plan")}${doc}`, { replace: true });
  }, [row?.id, row?.kind, plan, docId]);

  // u goes up: from a ticket to its plan, from a plan or a task home.
  useFallbackKeys((e) => {
    if (e.key !== "u" || !taskId) return false;
    setComposing(null);
    navigate(upPath(home.plans, taskId, row));
    return true;
  });

  // When the selected task leaves the rail, its neighbour takes its place:
  // for one Ben closed, the row below it when he closed it, else the one
  // above, since the list can reorder while it closes; otherwise the row now
  // where it was. Home selects nothing.
  const index = items.findIndex((i) => i.id === taskId);
  if (index >= 0) lastIndex.current = index;
  const closing = (id: string) => {
    const at = items.findIndex((i) => i.id === id);
    closedNext.current = at < 0 ? null : (items[at + 1] ?? items[at - 1])?.id ?? null;
  };
  useEffect(() => {
    if (!taskId || !view.data || row || hold || items.length === 0) return;
    const next = items.find((i) => i.id === closedNext.current) ?? items[Math.min(lastIndex.current, items.length - 1)];
    closedNext.current = null;
    setMovedTo(next.id);
    select(next.id);
  }, [taskId, view.data, row, hold, items]);

  // When the task Ben is on stops needing him, he is done with it for now:
  // the next row in the rail that needs him takes the selection. With
  // nothing left that needs him, it stays. A plan's page stays put: Ben
  // answers its cards and its tickets' there, and reads on.
  const current = index >= 0 ? items[index] : null;
  const shown = useRef<{ id: string; needsYou: boolean; index: number } | null>(null);
  useEffect(() => {
    if (!current) return;
    const was = shown.current;
    shown.current = { id: current.id, needsYou: current.needsYou, index };
    if (current.kind === "plan" || was?.id !== current.id || !was.needsYou || current.needsYou) return;
    const next = nextNeedsYouItem(items, was.index);
    if (!next) return;
    setMovedTo(next.id);
    select(next.id);
  }, [current?.id, current?.needsYou, items]);

  // A task that shows Needs you with no card is reported once, so the
  // daemon's log says whether a card went missing and why.
  const note = row && view.data ? noCardNote(row, sent, view.data.seq, Date.now() - view.dataUpdatedAt) : null;
  const key = note ? noteKey(note) : null;
  useEffect(() => {
    if (!note || !key || noted.has(key)) return;
    noted.add(key);
    sendPageNote(note).catch(() => {});
  }, [key]);

  const markSent = (id: string, isSent: boolean) =>
    setSent((s) => {
      const next = new Set(s);
      if (isSent) next.add(id);
      else next.delete(id);
      return next;
    });

  // Answering a task's card moves on straight away: nowhere while the task
  // has cards left, else to the next row of the rail with one. On a plan's
  // page it stays. The answered card leaves once the daemon closes it.
  const moveOn = (req: Request) => {
    markSent(req.id, true);
    const after = new Set(sent).add(req.id);
    if (req.task_id !== taskId || row?.kind === "plan") return;
    const next = nextToAnswer(items, rows, req.task_id, after);
    if (!next) return;
    setMovedTo(next.id);
    select(next.id);
  };

  // Approving a run stays on it, to watch it run; it is no longer a card.
  const watch = (req: Request) => {
    markSent(req.id, true);
    setWatched(req);
  };

  const onAnswer = async (req: Request, a: Answer) => {
    moveOn(req);
    setNotice(null);
    try {
      await send.mutateAsync({ request: req, a });
    } catch (e) {
      markSent(req.id, false);
      // A plan's page answers its tickets' cards in place, and stays.
      if (row?.kind !== "plan") select(req.task_id);
      // A card the daemon closed meanwhile (answered elsewhere, or withdrawn)
      // is gone from a fresh view; say so rather than show its refusal.
      const fresh = await view.refetch();
      if (fresh.data && !fresh.data.rows.some((r) => r.requests.some((q) => q.id === req.id))) {
        setNotice("that card closed before your answer arrived");
        return;
      }
      setActiveId(req.id);
      setNotice(e instanceof Error ? e.message : String(e));
      throw e;
    }
  };

  const actions = (
    <QueueActions
      onNewChat={() => setComposing("chat")}
      onNewTask={() => setComposing("task")}
      onNewPlan={() => setComposing("plan")}
      onNewParent={() => setComposing("parent")}
      onLater={() => setComposing("later")}
      onSettings={() => setComposing("settings")}
      later={laters.length}
    />
  );
  const forms = (
    <>
      {composing === "chat" && <NewChatForm onChat={(r) => pick(r.id)} onCancel={() => setComposing(null)} />}
      {composing === "task" && <QuickTaskForm selected={row} onFiled={(r) => pick(r.id)} onCancel={() => setComposing(null)} />}
      {composing === "plan" && <NewPlanForm selected={row} onStarted={(r) => pick(r.id)} onCancel={() => setComposing(null)} />}
      {composing === "parent" && <ParentForm onCancel={() => setComposing(null)} />}
      {composing === "settings" && <SettingsPane now={now} onClose={() => setComposing(null)} />}
      {composing === "later" && <LaterPane laters={laters} now={now} onClose={() => setComposing(null)} />}
    </>
  );

  if (!taskId) {
    return (
      <div className="flex h-svh flex-col border-t bg-background">
        <UpdateNotice />
        <TailnetNotice view={tailnet} />
        <GrantsStrip now={now} />
        <div className="relative isolate flex min-h-0 flex-1 flex-col">
          <Mark width={120} className="pointer-events-none absolute bottom-5 left-5 -z-10 opacity-[0.18] dark:opacity-[0.22]" />
          {actions}
          <QueueStatus now={now} />
          {view.error && <ErrorText className="m-3">{describe(view.error, tailnet)}</ErrorText>}
          {composing ? <div className="flex min-h-0 flex-1 flex-col">{forms}</div> : view.data && <HomeList home={home} rows={rows} sent={sent} now={now} onOpen={selectItem} />}
        </div>
      </div>
    );
  }

  return (
    <div className="flex h-svh flex-col border-t bg-background">
      <UpdateNotice />
      <TailnetNotice view={tailnet} />
      <GrantsStrip now={now} />
      <ResizablePanelGroup
        orientation="horizontal"
        className="min-h-0 flex-1"
        defaultLayout={layout.defaultLayout}
        onLayoutChanged={layout.onLayoutChanged}
      >
        <ResizablePanel id="queue" defaultSize="22%" minSize="264px" className={`${PANE} relative isolate bg-gray-50 dark:bg-sidebar`}>
          <Mark width={120} className="pointer-events-none absolute bottom-5 left-5 -z-10 opacity-[0.18] dark:opacity-[0.22]" />
          {view.error && <ErrorText className="m-3">{describe(view.error, tailnet)}</ErrorText>}
          {actions}
          <QueueStatus now={now} />
          {view.data && <RailList items={items} rows={rows} selectedId={row?.id ?? taskId} sent={sent} now={now} onSelect={selectItem} />}
        </ResizablePanel>
        <ResizableHandle className={HANDLE} />
        <ResizablePanel id="task" defaultSize="78%" minSize="480px" className={PANE}>
          {forms}
          {row && !composing && review && <CritView key={row.id} row={row} detail={detail.data ?? null} />}
          {row && !composing && !review && row.kind === "plan" && (
            <PaneSwitch key={row.id} moved={movedTo === row.id}>
              <PlanPage
                key={row.id}
                row={row}
                rows={rows}
                sent={sent}
                docId={docId ?? null}
                detail={detail.data ?? null}
                fetchedAt={detail.dataUpdatedAt}
                error={detail.error && !view.error ? describe(detail.error, tailnet) : null}
                now={now}
                activeId={activeId}
                notice={notice}
                term={term}
                onActivate={setActiveId}
                onAnswer={onAnswer}
                onDecided={moveOn}
                onOpenTask={(id, target) => {
                  term.openOn(id, target);
                  pick(id);
                }}
                onClosing={() => closing(row.id)}
              />
            </PaneSwitch>
          )}
          {row && !composing && !review && row.kind !== "plan" && (
            <PaneSwitch key={row.id} moved={movedTo === row.id}>
              <TaskPane
                key={row.id}
                row={row}
                plans={home.plans}
                docId={docId ?? null}
                detail={detail.data ?? null}
                error={detail.error && !view.error ? describe(detail.error, tailnet) : null}
                now={now}
                cards={cards}
                activeId={activeId}
                notice={notice}
                term={term}
                onActivate={setActiveId}
                onAnswer={onAnswer}
                onDecided={moveOn}
                watched={watched}
                onApproved={watch}
                onClosing={() => closing(row.id)}
              />
            </PaneSwitch>
          )}
        </ResizablePanel>
      </ResizablePanelGroup>
    </div>
  );
}

// PaneSwitch fades in a task the page moved to by itself, after Ben answered
// or closed the one before, so he sees it changed; one he picks shows at once.
function PaneSwitch({ moved, children }: { moved: boolean; children: ReactNode }) {
  return moved ? <Appear flat className="h-full min-h-0">{children}</Appear> : <div className="h-full min-h-0">{children}</div>;
}

function describe(e: Error, tailnet: TailnetView | null): string {
  const api = e as Partial<ApiError>;
  if (api.status === 401) return "Open this page from `hopper up`.";
  if (api.code === "unavailable" && offHome(tailnet)) {
    return `Daemon unreachable: the laptop is on ${tailnet.current}, the daemon on ${tailnet.home}.`;
  }
  if (api.code === "not_found") return "This task is gone.";
  return e.message;
}
