import { useEffect, useRef, useState } from "react";
import { useDefaultLayout, usePanelRef } from "react-resizable-panels";
import { ResizableHandle, ResizablePanel, ResizablePanelGroup } from "@/components/ui/resizable";
import { cn } from "@/lib/utils";
import type { Answer, Request, Review, Role, Row, Session, TaskDetail } from "~/api/client";
import { ChatActions } from "~/chat/ChatActions";
import { BarTarget } from "~/components/action/bar";
import { TypeIcon } from "~/components/icons";
import { RequestCard } from "~/components/requests/Card";
import { ErrorText } from "~/components/requests/common";
import { TaskBastion, useBastionNeed } from "~/components/status/Bastion";
import { waitingCount } from "~/components/terminal/asking";
import { AgentControls } from "~/components/terminal/AgentControls";
import { type TermTab, TerminalPane } from "~/components/terminal/TerminalPane";
import type { TerminalState } from "~/components/terminal/useTerminal";
import { useKeys } from "~/lib/keys";
import { age } from "~/lib/time";
import { DocList } from "~/review/DocList";
import { DocView } from "~/review/DocView";
import { Gallery } from "~/review/Gallery";
import { Brief } from "./Brief";
import { Links } from "./Links";
import { Notes } from "./Notes";
import { Close } from "./Close";
import { StageChip } from "./StageChip";
import { statusBesideChip } from "./stage";
import { TaskSettings } from "./TaskSettings";

interface Props {
  row: Row;
  docId: string | null;
  detail: TaskDetail | null;
  error: string | null;
  now: number;
  cards: Request[];
  activeId: string | null;
  notice: string | null;
  term: TerminalState;
  onActivate: (requestId: string) => void;
  onAnswer: (request: Request, a: Answer) => Promise<void>;
  onDecided: (request: Request) => void;
  // watched is the run Ben just approved, shown while it runs though it no
  // longer waits on him.
  watched: Request | null;
  onApproved: (request: Request) => void;
  // onClosing is Ben confirming the task's close, before it leaves the queue.
  onClosing: () => void;
}

// TERMINALS_SIZE keeps the bottom's height from before an empty Ask tab
// shrank it, across tasks and reloads, so it can grow back to it. A height at
// the minimum is not kept: the panel passes through it as it shrinks.
const TERMINALS_SIZE = "hopper-terminals-size";
const TERMINALS_MIN = 160;
const HANDLE = "after:w-2 hover:bg-ring focus-visible:ring-0 focus-visible:bg-ring aria-[orientation=horizontal]:after:h-2";
// The terminal tabs that are an agent, and the role each holds.
const agentRole: Record<string, Role | undefined> = { coder: "main", reviewer: "review" };
const cardLabels: Record<Request["type"], string> = {
  question: "Question",
  review: "Review",
  run: "Run",
  reviewers: "Reviewers",
  merge: "Merge",
  close: "Close",
  error: "Agent stopped",
  problem: "Problem",
  run_grant: "Grant",
};

// shownInCards is the text an open review already shows, so the brief does
// not repeat it.
function shownInCards(requests: Request[]): Set<string> {
  const shown = new Set<string>();
  for (const r of requests) {
    if (r.type !== "review") continue;
    const p = r.payload as Review;
    shown.add(p.summary);
    if (p.next) shown.add(p.next);
  }
  return shown;
}

// The newest live session in a role; the daemon lists only live ones.
function newest(sessions: Session[], role: Session["role"]): Session | undefined {
  return sessions.filter((s) => s.role === role).sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at))[0];
}

// termTabs are the bottom of the task: Ben's questions to its coder, first and
// shown by default, its agents, attached live, a shell in its worktree, and
// the output of the commands Ben approved for it. A task that never had a
// reviewer has no reviewer tab. A chat has one agent, and its message box is
// where Ben asks.
function termTabs(row: Row, detail: TaskDetail | null): TermTab[] {
  const sessions = detail?.sessions ?? [];
  const questions = detail?.questions ?? [];
  const coder = newest(sessions, "main");
  const reviewer = newest(sessions, "review");
  const attach = (id: string, label: string, s: Session | undefined, shell: boolean): TermTab => {
    if (s && (shell || s.tmux_name)) return { id, label, kind: "xterm", sessionId: s.id, shell };
    return { id, label, kind: "none", note: s ? `The ${label.toLowerCase()} is starting` : `No ${label.toLowerCase()} running` };
  };
  if (row.kind === "chat") {
    return [
      attach("coder", "Agent", coder, false),
      coder ? attach("shell", "Shell", coder, true) : { id: "shell", label: "Shell", kind: "none", note: "The shell opens in the agent's worktree, once it runs" },
      { id: "runs", label: "Approved commands", kind: "runs" },
    ];
  }
  return [
    { id: "ask", label: waitingCount(questions) > 0 ? `Ask · ${waitingCount(questions)} waiting` : "Ask", kind: "ask" },
    attach("coder", "Code agent", coder, false),
    ...(reviewer || detail?.had_reviewer ? [attach("reviewer", "Review agent", reviewer, false)] : []),
    coder ? attach("shell", "Shell", coder, true) : { id: "shell", label: "Shell", kind: "none", note: "The shell opens in the code agent's worktree, once it runs" },
    { id: "runs", label: "Approved commands", kind: "runs" },
  ];
}

// TaskPane is the selected task: its brief and its open cards side by side,
// over its terminals. A chat is its terminals beside its cards.
export function TaskPane(props: Props) {
  if (props.row.kind === "chat") return <ChatPane {...props} />;
  return <TicketPane {...props} />;
}

// ChatPane is a chat: its agent's terminal, or a doc of the chat's when one is
// open, beside what it asks of Ben and making it a ticket.
function ChatPane(props: Props) {
  const { row, detail, docId, term } = props;
  const loaded = detail?.task.id === row.id ? detail : null;
  const cols = useDefaultLayout({ id: "hopper-chat-split", storage: localStorage });
  const doc = docId && loaded ? loaded.docs.find((d) => d.id === docId) : undefined;
  return (
    <ResizablePanelGroup orientation="horizontal" defaultLayout={cols.defaultLayout} onLayoutChanged={cols.onLayoutChanged}>
      <ResizablePanel id="terminals" defaultSize="64%" minSize="360px" className="flex min-h-0 flex-col">
        {doc && loaded ? (
          <DocView key={doc.id} taskId={row.id} doc={doc} docs={loaded.docs} threads={loaded.threads ?? []} />
        ) : (
          <Terminals row={row} loaded={loaded} term={term} tabs={termTabs(row, loaded)} />
        )}
      </ResizablePanel>
      <ResizableHandle className={HANDLE} />
      <ResizablePanel id="actions" defaultSize="36%" minSize="320px" className="flex min-h-0 flex-col">
        <ActionColumn {...props} />
      </ResizablePanel>
    </ResizablePanelGroup>
  );
}

// Terminals is the task's terminal tabs, with the agent controls beside an
// agent's tab.
function Terminals({ row, loaded, term, tabs, onCompactHeight }: {
  row: Row;
  loaded: TaskDetail | null;
  term: TerminalState;
  tabs: TermTab[];
  onCompactHeight?: (h: number) => void;
}) {
  return (
    <TerminalPane
      key={row.id}
      tabs={tabs}
      onCompactHeight={onCompactHeight ?? (() => {})}
      tab={term.tab}
      taskId={row.id}
      output={term.output}
      onTab={term.show}
      onOutput={term.showOutput}
      aside={(t) => {
        const role = agentRole[t.id];
        if (!loaded || !role) return null;
        return (
          <AgentControls
            key={`${row.id}-${t.id}`}
            taskId={row.id}
            role={role}
            agent={loaded.agents?.find((a) => a.role === role)}
            harnesses={loaded.harnesses ?? []}
          />
        );
      }}
    />
  );
}

function TicketPane(props: Props) {
  const { row, detail, term } = props;
  const loaded = detail?.task.id === row.id ? detail : null;
  const rows = useDefaultLayout({ id: "hopper-task-rows", storage: localStorage });
  const cols = useDefaultLayout({ id: "hopper-brief-split", storage: localStorage });
  const tabs = termTabs(row, loaded);
  // An Ask tab with no questions yet shrinks the bottom to the tabs and its
  // box, and gives the space back once there is one or another tab shows.
  const terminals = usePanelRef();
  const [compactHeight, setCompactHeight] = useState(0);
  const shown = tabs.find((t) => t.id === term.tab) ?? tabs[0];
  const compact = loaded !== null && shown.kind === "ask" && (loaded.questions ?? []).length === 0 && compactHeight > 0;
  // The compact bottom is not kept as the layout: the next task or reload
  // starts from the height Ben chose.
  const compactNow = useRef(compact);
  compactNow.current = compact;
  useEffect(() => {
    const panel = terminals.current;
    if (!panel) return;
    if (compact && !panel.isCollapsed()) panel.collapse();
    if (!compact && panel.isCollapsed()) panel.resize(localStorage.getItem(TERMINALS_SIZE) ?? "38%");
  }, [compact, compactHeight]);
  return (
    <ResizablePanelGroup orientation="vertical" defaultLayout={rows.defaultLayout}
      onLayoutChanged={(layout) => {
        if (!compactNow.current && !terminals.current?.isCollapsed()) rows.onLayoutChanged(layout);
      }}
    >
      <ResizablePanel id="top" defaultSize="62%" minSize="240px" className="flex min-h-0">
        <ResizablePanelGroup orientation="horizontal" defaultLayout={cols.defaultLayout} onLayoutChanged={cols.onLayoutChanged}>
          <ResizablePanel id="brief" defaultSize="57%" minSize="280px" className="flex min-h-0 flex-col">
            <BriefColumn {...props} loaded={loaded} />
          </ResizablePanel>
          <ResizableHandle className={HANDLE} />
          <ResizablePanel id="actions" defaultSize="43%" minSize="360px" className="flex min-h-0 flex-col">
            <ActionColumn {...props} />
          </ResizablePanel>
        </ResizablePanelGroup>
      </ResizablePanel>
      <ResizableHandle className={HANDLE} />
      <ResizablePanel
        id="terminals"
        panelRef={terminals}
        defaultSize="38%"
        minSize={`${TERMINALS_MIN}px`}
        collapsible
        collapsedSize={`${compactHeight}px`}
        onResize={(size) => {
          if (size.inPixels > TERMINALS_MIN + 1 && !terminals.current?.isCollapsed()) localStorage.setItem(TERMINALS_SIZE, `${size.asPercentage}%`);
        }}
        className="flex min-h-0 flex-col"
      >
        <Terminals row={row} loaded={loaded} term={term} tabs={tabs} onCompactHeight={setCompactHeight} />
      </ResizablePanel>
    </ResizablePanelGroup>
  );
}

// BriefColumn is the task's brief, or a doc of the task's when one is open.
function BriefColumn({ row, docId, error, now, cards, loaded }: Props & { loaded: TaskDetail | null }) {
  if (docId && loaded) {
    const doc = loaded.docs.find((d) => d.id === docId);
    if (doc) return <DocView key={doc.id} taskId={row.id} doc={doc} docs={loaded.docs} threads={loaded.threads ?? []} />;
  }
  return (
    <div className="no-scrollbar h-full overflow-y-auto px-6 pt-5 pb-8">
      <h2 className="text-[20px] leading-[1.2] font-medium tracking-[-0.022em] text-blue-800 [overflow-wrap:anywhere] dark:text-white">{row.title}</h2>
      <div className="mt-2 flex min-w-0 items-center gap-2">
        {row.ticket && <span className="shrink-0 text-[13px] text-muted-foreground tabular-nums">{row.ticket}</span>}
        <StageChip row={row} now={now} className="min-w-0" />
      </div>
      <TaskSettings key={row.id} row={row} />
      {error && <ErrorText>{error}</ErrorText>}
      {loaded && <BriefAndWork row={row} now={now} cards={cards} loaded={loaded} />}
    </div>
  );
}

// BriefAndWork is what the agent keeps on the task: its brief, notes from
// outside, links and docs.
function BriefAndWork({ row, now, cards, loaded }: { row: Row; now: number; cards: Request[]; loaded: TaskDetail }) {
  return (
    <>
      <div className="mt-4">
        <Brief brief={loaded.brief && { ...loaded.brief, status: statusBesideChip(loaded.brief.status, row.pr) }} shown={shownInCards(row.requests)} />
        <Notes notes={loaded.notes ?? []} now={now} ci={row.pr?.ci} />
      </div>
      <Links taskId={row.id} links={loaded.links ?? []} oKey={!cards.some((c) => c.type === "close")} />
      <Gallery taskId={row.id} docs={loaded.docs ?? []} threads={loaded.threads ?? []} />
      <DocList taskId={row.id} docs={loaded.docs ?? []} threads={loaded.threads ?? []} />
    </>
  );
}

// ActionColumn is what the task asks of Ben: its open cards, with the active
// card's actions pinned at the bottom, each saying what it does.
// ChatHeader names the chat and its repo over its cards.
function ChatHeader({ row, now, error }: { row: Row; now: number; error: string | null }) {
  return (
    <div className="border-b px-6 pt-5 pb-4">
      <h2 className="text-[17px] leading-[1.25] font-medium tracking-[-0.02em] text-blue-800 [overflow-wrap:anywhere] dark:text-white">{row.title}</h2>
      <div className="mt-2 flex min-w-0 items-center gap-2">
        {row.repo && <span className="shrink-0 text-[13px] text-muted-foreground">{row.repo}</span>}
        <StageChip row={row} now={now} className="min-w-0" />
      </div>
      {error && <ErrorText>{error}</ErrorText>}
    </div>
  );
}

function ActionColumn({ row, detail, error, now, cards, activeId, notice, term, onActivate, onAnswer, onDecided, watched, onApproved, onClosing }: Props) {
  const [bar, setBar] = useState<HTMLElement | null>(null);
  const [confirming, setConfirming] = useState(false);
  const active = cards.find((r) => r.id === activeId) ?? cards[0];
  // [ and ] move between the task's cards, so one sitting below is reachable;
  // { and } are the bottom tabs'.
  const sections = useRef(new Map<string, HTMLElement>());
  useKeys((e) => {
    if (cards.length < 2 || (e.key !== "[" && e.key !== "]")) return false;
    const next = cards[(cards.indexOf(active) + (e.key === "]" ? 1 : cards.length - 1)) % cards.length];
    onActivate(next.id);
    sections.current.get(next.id)?.scrollIntoView({ block: "nearest" });
    return true;
  });
  const need = useBastionNeed(row.id);
  const closes = row.kind === "chat" || (row.kind === "task" && row.stage !== "closed");
  const closeShown = closes && cards.length === 0 && !need;
  const watching = watched?.task_id === row.id && !cards.some((c) => c.id === watched.id) ? watched : null;
  const acting = cards.length > 0 || row.state === "needs you" || closeShown || need !== null || notice !== null;
  return (
    <BarTarget.Provider value={bar}>
      <div className="no-scrollbar flex min-h-0 flex-1 flex-col overflow-y-auto">
        {row.kind === "chat" && <ChatHeader row={row} now={now} error={error} />}
        {cards.length === 0 && !need && !watching && row.kind !== "chat" && <p className="px-6 pt-5 text-[13px] text-muted-foreground">Nothing waiting on you</p>}
        {watching && (
          <section className="border-b px-6 pt-5 pb-6">
            <p className="mb-2 flex items-center gap-2 text-[12px] text-muted-foreground">
              <TypeIcon type="run" className="size-3.5" />
              Run · approved
            </p>
            <RequestCard request={watching} active={false} onAnswer={onAnswer} onExecuting={term.onExecuting} onOpen={term.showOutput} />
          </section>
        )}
        {cards.map((r) => (
          <section
            key={r.id}
            ref={(el) => {
              if (el) sections.current.set(r.id, el);
              else sections.current.delete(r.id);
            }}
            aria-current={(cards.length > 1 && r === active) || undefined}
            onClick={() => onActivate(r.id)}
            className={cn("border-b px-6 pt-5 pb-6 last-of-type:border-b-0", cards.length > 1 && r === active && "shadow-[inset_2px_0_0_var(--color-blue-500)]")}
          >
            <p className="mb-2 flex items-center gap-2 text-[12px] text-muted-foreground">
              <TypeIcon type={r.type} className="size-3.5" />
              {cardLabels[r.type] ?? r.type} · {age(r.created_at, now)}
            </p>
            <RequestCard
              request={r}
              active={r === active}
              pr={row.pr}
              onAnswer={onAnswer}
              onExecuting={term.onExecuting}
              onOpen={term.showOutput}
              onDecided={() => onDecided(r)}
              onApproved={() => onApproved(r)}
            />
          </section>
        ))}
        {row.kind === "chat" && <ChatActions key={row.id} row={row} />}
        {row.kind === "chat" && detail?.task.id === row.id && (
          <div className="px-6 pb-6">
            <Links taskId={row.id} links={detail.links ?? []} oKey={!cards.some((c) => c.type === "close")} />
            <Gallery taskId={row.id} docs={detail.docs ?? []} threads={detail.threads ?? []} />
            <DocList taskId={row.id} docs={detail.docs ?? []} threads={detail.threads ?? []} />
          </div>
        )}
        {acting && (
          <div className="sticky bottom-0 shrink-0 border-t bg-gray-25 px-6 py-3.5 dark:bg-white/[0.03]">
            {notice && <ErrorText className="mt-0 mb-2">Not sent: {notice}</ErrorText>}
            {cards.length > 1 && !confirming && <p className="mb-2 text-[12px] text-muted-foreground">Answering {cards.indexOf(active) + 1} of {cards.length}; [ and ] switch cards</p>}
            {need && <TaskBastion need={need} />}
            {cards.length === 0 && !need && row.state === "needs you" && <p className={cn("text-[13px]", closeShown && "mb-2.5")}>Needs you: {row.reason}</p>}
            {closes && (
              <div className={cn(cards.length > 0 && "empty:hidden mb-2.5")}>
                <Close
                  key={row.id}
                  row={row}
                  detail={detail?.task.id === row.id ? detail : null}
                  shown={closeShown}
                  yieldD={active?.type === "run"}
                  onClosing={onClosing}
                  onConfirming={setConfirming}
                />
              </div>
            )}
            <div ref={setBar} className={cn(confirming && "hidden")} />
          </div>
        )}
      </div>
    </BarTarget.Provider>
  );
}
