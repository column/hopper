import { useState } from "react";
import { useDefaultLayout } from "react-resizable-panels";
import { ResizableHandle, ResizablePanel, ResizablePanelGroup } from "@/components/ui/resizable";
import { cn } from "@/lib/utils";
import type { Answer, Request, Review, Role, Row, Session, TaskDetail, TaskQuestion } from "~/api/client";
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
import { age } from "~/lib/time";
import { DocList } from "~/review/DocList";
import { DocView } from "~/review/DocView";
import { Gallery } from "~/review/Gallery";
import { Brief } from "./Brief";
import { Links } from "./Links";
import { Notes } from "./Notes";
import { Close } from "./Close";
import { SkipReview } from "./SkipReview";
import { StageChip } from "./StageChip";
import { statusBesideChip } from "./stage";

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
}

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
// shown by default, its two agents, attached live, a shell in its worktree,
// and the output of the commands Ben approved for it.
function termTabs(sessions: Session[], questions: TaskQuestion[]): TermTab[] {
  const coder = newest(sessions, "main");
  const reviewer = newest(sessions, "review");
  const attach = (id: string, label: string, s: Session | undefined, shell: boolean): TermTab =>
    s ? { id, label, kind: "xterm", sessionId: s.id, shell } : { id, label, kind: "none", note: `No ${label.toLowerCase()} running` };
  return [
    { id: "ask", label: waitingCount(questions) > 0 ? `Ask · ${waitingCount(questions)} waiting` : "Ask", kind: "ask" },
    attach("coder", "Code agent", coder, false),
    attach("reviewer", "Review agent", reviewer, false),
    coder ? attach("shell", "Shell", coder, true) : { id: "shell", label: "Shell", kind: "none", note: "The shell opens in the code agent's worktree, once it runs" },
    { id: "runs", label: "Approved commands", kind: "runs" },
  ];
}

// TaskPane is the selected task: its brief and its open cards side by side,
// over its terminals.
export function TaskPane(props: Props) {
  const { row, detail, term } = props;
  const loaded = detail?.task.id === row.id ? detail : null;
  const rows = useDefaultLayout({ id: "hopper-task-rows", storage: localStorage });
  const cols = useDefaultLayout({ id: "hopper-brief-split", storage: localStorage });
  return (
    <ResizablePanelGroup orientation="vertical" defaultLayout={rows.defaultLayout} onLayoutChanged={rows.onLayoutChanged}>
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
      <ResizablePanel id="terminals" defaultSize="38%" minSize="160px" className="flex min-h-0 flex-col">
        <TerminalPane
          key={row.id}
          tabs={termTabs(loaded?.sessions ?? [], loaded?.questions ?? [])}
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
      <StageChip row={row} now={now} className="mt-2" />
      {error && <ErrorText>{error}</ErrorText>}
      {loaded && (
        <div className="mt-4">
          <Brief brief={loaded.brief && { ...loaded.brief, status: statusBesideChip(loaded.brief.status, row.pr) }} shown={shownInCards(row.requests)} />
          <Notes notes={loaded.notes ?? []} now={now} ci={row.pr?.ci} />
        </div>
      )}
      {loaded && <Links taskId={row.id} links={loaded.links ?? []} oKey={!cards.some((c) => c.type === "close")} />}
      {loaded && <Gallery taskId={row.id} docs={loaded.docs ?? []} threads={loaded.threads ?? []} />}
      {loaded && <DocList taskId={row.id} docs={loaded.docs ?? []} threads={loaded.threads ?? []} />}
    </div>
  );
}

// ActionColumn is what the task asks of Ben: its open cards, with the active
// card's actions pinned at the bottom, each saying what it does.
function ActionColumn({ row, detail, now, cards, activeId, notice, term, onActivate, onAnswer, onDecided }: Props) {
  const [bar, setBar] = useState<HTMLElement | null>(null);
  const active = cards.find((r) => r.id === activeId) ?? cards[0];
  const skippable = cards.length === 0 && row.actions.includes("skip-review");
  const need = useBastionNeed(row.id);
  const closes = row.kind === "chat" || (row.kind === "task" && row.stage !== "closed");
  const closeShown = closes && cards.length === 0 && !need;
  const acting = cards.length > 0 || row.state === "needs you" || skippable || closeShown || need !== null || notice !== null;
  return (
    <BarTarget.Provider value={bar}>
      <div className="no-scrollbar flex min-h-0 flex-1 flex-col overflow-y-auto">
        {cards.length === 0 && !need && row.kind !== "chat" && <p className="px-6 pt-5 text-[13px] text-muted-foreground">Nothing waiting on you</p>}
        {cards.map((r) => (
          <section
            key={r.id}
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
              onAnswer={onAnswer}
              onExecuting={term.onExecuting}
              onOpen={term.showOutput}
              onDecided={() => onDecided(r)}
            />
          </section>
        ))}
        {row.kind === "chat" && <ChatActions key={row.id} row={row} />}
        {acting && (
          <div className="sticky bottom-0 shrink-0 border-t bg-gray-25 px-6 py-3.5 dark:bg-white/[0.03]">
            {notice && <ErrorText className="mt-0 mb-2">Not sent: {notice}</ErrorText>}
            {cards.length > 1 && <p className="mb-2 text-[12px] text-muted-foreground">Answering {cards.indexOf(active) + 1} of {cards.length}; click a card to switch</p>}
            {need && <TaskBastion need={need} />}
            {cards.length === 0 && !need && row.state === "needs you" && <p className={cn("text-[13px]", (skippable || closeShown) && "mb-2.5")}>Needs you: {row.reason}</p>}
            {skippable && <SkipReview key={row.id} row={row} />}
            {closes && (
              <div className={cn(skippable && "mt-2", cards.length > 0 && "empty:hidden mb-2.5")}>
                <Close
                  key={row.id}
                  row={row}
                  detail={detail?.task.id === row.id ? detail : null}
                  shown={closeShown}
                  yieldD={active?.type === "run"}
                />
              </div>
            )}
            <div ref={setBar} />
          </div>
        )}
      </div>
    </BarTarget.Provider>
  );
}
