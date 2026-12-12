import { type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import { useDefaultLayout } from "react-resizable-panels";
import { useNavigate, useParams } from "react-router";
import { ResizableHandle, ResizablePanel, ResizablePanelGroup } from "@/components/ui/resizable";
import { type Answer, type ApiError, type Request, type Row, sendPageNote, type TailnetView } from "~/api/client";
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
import { nextNeedsYou, nextWaiting, openCards, orderTasks, parentsOf } from "~/components/queue/order";
import { Appear } from "~/components/action/grow";
import { QueueList } from "~/components/queue/QueueList";
import { ErrorText } from "~/components/requests/common";
import { SettingsPane } from "~/components/settings/SettingsPane";
import { GrantsStrip } from "~/components/status/Grants";
import { QueueStatus } from "~/components/status/QueueStatus";
import { offHome, TailnetNotice } from "~/components/status/Tailnet";
import { UpdateNotice } from "~/components/status/Update";
import { TaskPane } from "~/components/task/TaskPane";
import { useTerminal } from "~/components/terminal/useTerminal";
import { showBadge } from "~/lib/badge";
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

// QueuePage is the whole page: the queue, and the selected task beside it.
// In review, Crit takes everything right of the queue.
export function QueuePage({ review = false }: { review?: boolean }) {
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
  const select = (id: string) => {
    setActiveId(null);
    setWatched(null);
    setNotice(null);
    navigate(`/tasks/${id}`, { replace: true });
  };
  // pick is Ben choosing a task, which closes a form; the selection moving on
  // by itself leaves a draft alone.
  const pick = (id: string) => {
    setComposing(null);
    closedNext.current = null;
    setMovedTo(null);
    select(id);
  };

  // The first task is selected until Ben picks one. When the selected task
  // leaves the list, its neighbour takes its place: for one Ben closed, the
  // row below it when he closed it, else the one above, since the list can
  // reorder while it closes; otherwise the row now where it was.
  const index = tasks.findIndex((t) => t.id === taskId);
  if (index >= 0) lastIndex.current = index;
  const closing = (id: string) => {
    const at = tasks.findIndex((t) => t.id === id);
    closedNext.current = at < 0 ? null : (tasks[at + 1] ?? tasks[at - 1])?.id ?? null;
  };
  useEffect(() => {
    if (!view.data || row || hold || tasks.length === 0) return;
    const next = tasks.find((t) => t.id === closedNext.current) ?? tasks[Math.min(lastIndex.current, tasks.length - 1)];
    closedNext.current = null;
    setMovedTo(next.id);
    select(next.id);
  }, [view.data, row, hold, tasks]);

  // When the selected task leaves needs you, Ben is done with it for now:
  // the task now in its place in needs you takes the selection. With nothing
  // left that needs him, it stays.
  const shown = useRef<{ id: string; state: Row["state"]; index: number } | null>(null);
  useEffect(() => {
    if (!row) return;
    const was = shown.current;
    shown.current = { id: row.id, state: row.state, index };
    if (was?.id !== row.id || was.state !== "needs you" || row.state === "needs you") return;
    const next = nextNeedsYou(tasks, was.index);
    if (!next) return;
    setMovedTo(next.id);
    select(next.id);
  }, [row?.id, row?.state, tasks]);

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

  // Answering moves on straight away: to the task's next card, else to the
  // next task still waiting. The answered card leaves once the daemon closes it.
  const moveOn = (req: Request) => {
    markSent(req.id, true);
    const after = new Set(sent).add(req.id);
    if (req.task_id !== taskId || (row && openCards(row, after).length > 0)) return;
    const next = nextWaiting(tasks, req.task_id, after);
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
      select(req.task_id);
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
          <QueueActions
            onNewChat={() => setComposing("chat")}
            onNewTask={() => setComposing("task")}
            onNewPlan={() => setComposing("plan")}
            onNewParent={() => setComposing("parent")}
            onLater={() => setComposing("later")}
            onSettings={() => setComposing("settings")}
            later={laters.length}
          />
          <QueueStatus now={now} />
          {view.data && <QueueList tasks={tasks} selectedId={row?.id ?? null} sent={sent} now={now} parents={parents} onSelect={pick} />}
        </ResizablePanel>
        <ResizableHandle className={HANDLE} />
        <ResizablePanel id="task" defaultSize="78%" minSize="480px" className={PANE}>
          {composing === "chat" && <NewChatForm onChat={(r) => pick(r.id)} onCancel={() => setComposing(null)} />}
          {composing === "task" && <QuickTaskForm selected={row} onFiled={(r) => pick(r.id)} onCancel={() => setComposing(null)} />}
          {composing === "plan" && <NewPlanForm selected={row} onStarted={(r) => pick(r.id)} onCancel={() => setComposing(null)} />}
          {composing === "parent" && <ParentForm onCancel={() => setComposing(null)} />}
          {composing === "settings" && <SettingsPane now={now} onClose={() => setComposing(null)} />}
          {composing === "later" && <LaterPane laters={laters} now={now} onClose={() => setComposing(null)} />}
          {row && !composing && review && <CritView key={row.id} row={row} detail={detail.data ?? null} />}
          {row && !composing && !review && (
            <PaneSwitch key={row.id} moved={movedTo === row.id}>
              <TaskPane
                key={row.id}
                row={row}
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
