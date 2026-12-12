import { type ReactNode, useRef, useState } from "react";
import { useDefaultLayout } from "react-resizable-panels";
import { Link, useNavigate } from "react-router";
import { ResizableHandle, ResizablePanel, ResizablePanelGroup } from "@/components/ui/resizable";
import { cn } from "@/lib/utils";
import type { Answer, PlanRef, PlanSummary, Request, Review, Role, Row, Session, TaskDetail } from "~/api/client";
import { ChatActions } from "~/chat/ChatActions";
import { BarTarget } from "~/components/action/bar";
import { Grow } from "~/components/action/grow";
import { planOf, taskPath } from "~/components/home/home";
import { TypeIcon } from "~/components/icons";
import { RequestCard } from "~/components/requests/Card";
import { ErrorText } from "~/components/requests/common";
import { finished } from "~/components/requests/selection";
import { useRun } from "~/api/queries";
import { TaskBastion, useBastionNeed } from "~/components/status/Bastion";
import { AgentControls } from "~/components/terminal/AgentControls";
import { type TermTab, TerminalPane } from "~/components/terminal/TerminalPane";
import type { TerminalState } from "~/components/terminal/useTerminal";
import { useKeys } from "~/lib/keys";
import { age } from "~/lib/time";
import { DocList } from "~/review/DocList";
import { DocView } from "~/review/DocView";
import { Gallery } from "~/review/Gallery";
import { HiddenDocs } from "~/review/hide";
import { Brief } from "./Brief";
import { Checks } from "./Checks";
import { CI } from "./CI";
import { Clips } from "./Clips";
import { useDetails } from "./details";
import { Links } from "./Links";
import { Notes, PRComments } from "./Notes";
import { MakePlan } from "./MakePlan";
import { Close } from "./Close";
import { Paused } from "./Paused";
import { StageChip } from "./StageChip";
import { statusBesideChip } from "./stage";
import { TaskSettings } from "./TaskSettings";

interface Props {
  row: Row;
  // plans are the plans home lists, for the link up to a ticket's plan.
  plans: PlanSummary[];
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

const HANDLE = "after:w-2 hover:bg-ring focus-visible:ring-0 focus-visible:bg-ring aria-[orientation=horizontal]:after:h-2";
// The terminal tabs that are an agent, and the role each holds.
const agentRole: Record<string, Role | undefined> = { coder: "main", reviewer: "review" };
export const cardLabels: Record<Request["type"], string> = {
  question: "Question",
  review: "Review",
  run: "Run",
  reviewers: "Reviewers",
  merge: "Merge",
  close: "Close",
  done: "Done",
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

// termTabs are the middle of the task: its agents, attached live, a shell in
// its worktree, and the output of the commands Ben approved for it. A task
// that never had a reviewer has no reviewer tab.
export function termTabs(row: Row, detail: TaskDetail | null): TermTab[] {
  const sessions = detail?.sessions ?? [];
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
  if (row.kind === "plan") {
    return [
      attach("coder", "Plan agent", coder, false),
      coder ? attach("shell", "Shell", coder, true) : { id: "shell", label: "Shell", kind: "none", note: "The shell opens in the plan's directory, once its agent runs" },
      { id: "runs", label: "Approved commands", kind: "runs" },
    ];
  }
  return [
    attach("coder", "Code agent", coder, false),
    ...(reviewer || detail?.had_reviewer ? [attach("reviewer", "Review agent", reviewer, false)] : []),
    coder ? attach("shell", "Shell", coder, true) : { id: "shell", label: "Shell", kind: "none", note: "The shell opens in the code agent's worktree, once it runs" },
    { id: "runs", label: "Approved commands", kind: "runs" },
  ];
}

const detailsKey = "hopper-task-details";

// TaskPane is the selected task or chat. A task opens on its brief: its
// header, open cards, the brief's fixed fields and its links, with its
// terminals and docs behind Details. A chat keeps its brief beside its
// terminals.
export function TaskPane(props: Props) {
  return props.row.kind === "chat" ? <ChatPane {...props} /> : <TicketPane {...props} />;
}

// ChatPane is a chat: everything Ben acts on or reads on the left, beside
// its terminals, or one of its docs when one is open.
function ChatPane(props: Props) {
  const { row, detail, docId, term, cards, now } = props;
  const loaded = detail?.task.id === row.id ? detail : null;
  const cols = useDefaultLayout({ id: "hopper-chat-split-v2", storage: localStorage });
  const doc = docId && loaded ? loaded.docs.find((d) => d.id === docId) : undefined;
  return (
    <div className="flex h-full min-h-0">
      <ResizablePanelGroup orientation="horizontal" className="min-w-0 flex-1" defaultLayout={cols.defaultLayout} onLayoutChanged={cols.onLayoutChanged}>
        <ResizablePanel id="actions" defaultSize="36%" minSize="320px" className="flex min-h-0 flex-col">
          <ActionColumn {...props} header={<Header row={row} now={now} error={props.error} />}>
            {loaded && <BriefAndWork row={row} now={now} cards={cards} loaded={loaded} />}
          </ActionColumn>
        </ResizablePanel>
        <ResizableHandle className={HANDLE} />
        <ResizablePanel id="terminals" defaultSize="64%" minSize="360px" className="flex min-h-0 flex-col">
          {doc && loaded ? (
            <DocView key={doc.id} taskId={row.id} doc={doc} docs={loaded.docs} threads={loaded.threads ?? []} />
          ) : (
            <Terminals row={row} loaded={loaded} term={term} tabs={termTabs(row, loaded)} />
          )}
        </ResizablePanel>
      </ResizablePanelGroup>
    </div>
  );
}

// TicketPane is a task: its header, cards and brief, and beside them, while
// Details is open or a doc route names one of its docs, its terminals or
// that doc.
function TicketPane(props: Props) {
  const { row, detail, docId, plans, cards, now } = props;
  const loaded = detail?.task.id === row.id ? detail : null;
  const doc = docId && loaded ? loaded.docs.find((d) => d.id === docId) : undefined;
  const navigate = useNavigate();
  const tabs = termTabs(row, loaded);
  const details = useDetails(detailsKey, props.term, tabs, { shown: !!docId, leave: () => navigate(taskPath(row.id, false)) });
  const open = details.open;
  const cols = useDefaultLayout({ id: "hopper-task-split", storage: localStorage, panelIds: open ? ["brief", "details"] : ["brief"] });
  const plan = parentPlan(loaded, plans, row);
  return (
    <div className="flex h-full min-h-0">
      <ResizablePanelGroup orientation="horizontal" className="min-w-0 flex-1" defaultLayout={cols.defaultLayout} onLayoutChanged={cols.onLayoutChanged}>
        <ResizablePanel id="brief" defaultSize={open ? "40%" : "100%"} minSize="360px" className="flex min-h-0 flex-col">
          <ActionColumn
            {...props}
            term={details.term}
            header={<TicketHeader row={row} plan={plan} now={now} error={props.error} details={open} onDetails={details.toggle} />}
          >
            {loaded && <TicketBrief row={row} now={now} cards={cards} loaded={loaded} details={open} />}
          </ActionColumn>
        </ResizablePanel>
        {open && <ResizableHandle className={HANDLE} />}
        {open && (
          <ResizablePanel id="details" defaultSize="60%" minSize="360px" className="flex min-h-0 flex-col">
            {doc && loaded ? (
              <DocView key={doc.id} taskId={row.id} doc={doc} docs={loaded.docs} threads={loaded.threads ?? []} />
            ) : (
              <Terminals row={row} loaded={loaded} term={details.term} tabs={tabs} focus={details.focus} />
            )}
          </ResizablePanel>
        )}
      </ResizablePanelGroup>
      {row.kind === "task" && <TaskSettings key={row.id} row={row} />}
    </div>
  );
}

// Terminals is the task's terminal tabs, with the agent controls beside an
// agent's tab.
export function Terminals({ row, loaded, term, tabs, focus }: { row: Row; loaded: TaskDetail | null; term: TerminalState; tabs: TermTab[]; focus?: boolean }) {
  return (
    <TerminalPane
      key={row.id}
      focus={focus}
      tabs={tabs}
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
            models={loaded.models ?? {}}
          />
        );
      }}
    />
  );
}

// Watching shows the run Ben just approved while it runs, and leaves once
// every step has ended: the Approved commands tab keeps it after that.
function Watching({ request, term, onAnswer }: { request: Request; term: TerminalState; onAnswer: Props["onAnswer"] }) {
  const run = useRun(request.id);
  if (run.data && finished(run.data.steps)) return null;
  return (
    <section className="border-t px-6 pt-5 pb-6">
      <p className="mb-2 flex items-center gap-2 text-meta text-muted-foreground">
        <TypeIcon type="run" className="size-3.5" />
        Run · approved
      </p>
      <RequestCard request={request} active={false} onAnswer={onAnswer} onExecuting={term.onExecuting} onOpen={term.showOutput} />
    </section>
  );
}

// Header names the task and its ticket, or the chat and its repo, over its
// cards.
function Header({ row, now, error }: { row: Row; now: number; error: string | null }) {
  return (
    <div className="border-b px-6 pt-5 pb-4">
      <h2 className="text-heading font-medium text-blue-800 [overflow-wrap:anywhere] dark:text-white">{row.title}</h2>
      <div className="mt-2 flex min-w-0 items-center gap-2">
        {row.kind === "chat"
          ? row.repo && <span className="shrink-0 text-note text-muted-foreground">{row.repo}</span>
          : row.ticket && <span className="shrink-0 text-note text-muted-foreground tabular-nums">{row.ticket}</span>}
        <StageChip row={row} now={now} className="min-w-0" />
      </div>
      {error && <ErrorText>{error}</ErrorText>}
    </div>
  );
}

// parentPlan is the plan a ticket belongs to: as its detail names it, which
// covers an ended plan, else from home's plans until the detail loads.
function parentPlan(loaded: TaskDetail | null, plans: PlanSummary[], row: Row): PlanRef | undefined {
  if (loaded) return loaded.parent_plan;
  const p = planOf(plans, row.id, row);
  return p && p.task_id !== row.id ? p : undefined;
}

// TicketHeader names the task, its ticket and the plan it belongs to, with
// its step and the Details toggle.
function TicketHeader({ row, plan, now, error, details, onDetails }: { row: Row; plan?: PlanRef; now: number; error: string | null; details: boolean; onDetails: () => void }) {
  return (
    <div className="border-b px-6 pt-5 pb-4">
      <div className="flex min-w-0 items-start gap-3">
        <h2 className="min-w-0 flex-1 text-heading font-medium text-blue-800 [overflow-wrap:anywhere] dark:text-white">{row.title}</h2>
        <button
          type="button"
          aria-pressed={details}
          onClick={onDetails}
          className="-mr-1.5 flex shrink-0 items-center gap-1.5 rounded px-1.5 py-1 text-note text-muted-foreground hover:bg-gray-100 hover:text-foreground aria-pressed:text-foreground dark:hover:bg-white/[0.06]"
        >
          Details <kbd className="text-mini text-muted-foreground">i</kbd>
        </button>
      </div>
      <div className="mt-2 flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
        {row.ticket && <span className="shrink-0 text-note text-muted-foreground tabular-nums">{row.ticket}</span>}
        {plan && (
          <Link to={taskPath(plan.task_id, true)} className="min-w-0 truncate text-note text-blue-600 underline-offset-2 hover:underline dark:text-blue-300">
            ‹ {plan.title}
          </Link>
        )}
        <StageChip row={row} now={now} className="min-w-0" />
      </div>
      {error && <ErrorText>{error}</ErrorText>}
    </div>
  );
}

// TicketBrief is what Ben reads on a task, in order: its brief's goal, Live,
// checks, Next and todos, then its links with its PR's CI, and notes from
// outside. Its docs and clips show with Details.
function TicketBrief({ row, now, cards, loaded, details }: { row: Row; now: number; cards: Request[]; loaded: TaskDetail; details: boolean }) {
  const brief = loaded.brief && { ...loaded.brief, status: statusBesideChip(loaded.brief.status, row.pr) };
  const docs = loaded.docs ?? [];
  const threads = loaded.threads ?? [];
  return (
    <>
      <Paused row={row} now={now} />
      <div className="border-b px-6 pt-5 pb-6 empty:hidden">
        <Brief
          taskId={row.id}
          row={row}
          now={now}
          brief={brief}
          todos={loaded.todos ?? []}
          checks={<Checks checks={row.checks} now={now} />}
          open={!row.closed_at}
          shown={shownInCards(row.requests)}
          fold
        />
      </div>
      <div className="border-b px-6 pt-5 pb-6 empty:hidden">
        <CI pr={row.pr} notes={loaded.notes ?? []} />
        <Links taskId={row.id} links={loaded.links ?? []} oKey={!cards.some((c) => c.type === "close")} className="mt-4 first:mt-0" />
      </div>
      <div className="border-b px-6 pt-5 pb-6 empty:hidden">
        <PRComments taskId={row.id} notes={loaded.notes ?? []} now={now} />
      </div>
      <div className="border-b px-6 pt-5 pb-6 empty:hidden">
        <Notes notes={loaded.notes ?? []} now={now} />
      </div>
      {details && (
        <div className="px-6 pb-6 empty:hidden">
          <Clips taskId={row.id} clips={loaded.clips ?? []} />
          <Gallery taskId={row.id} docs={docs} threads={threads} />
          <DocList taskId={row.id} docs={docs} threads={threads} />
          <HiddenDocs taskId={row.id} docs={docs} />
        </div>
      )}
    </>
  );
}

// BriefAndWork is what Ben reads on the task: its brief, its PR's CI, notes
// from outside, links and docs.
function BriefAndWork({ row, now, cards, loaded }: { row: Row; now: number; cards: Request[]; loaded: TaskDetail }) {
  const brief = loaded.brief && { ...loaded.brief, status: statusBesideChip(loaded.brief.status, row.pr) };
  return (
    <>
      <Paused row={row} now={now} />
      <div className="border-b px-6 pt-5 pb-6 empty:hidden">
        <Brief taskId={row.id} row={row} now={now} brief={brief} todos={loaded.todos ?? []} clips={loaded.clips ?? []} open={!row.closed_at} shown={shownInCards(row.requests)} />
      </div>
      <div className="border-b px-6 pt-5 pb-6 empty:hidden">
        <Checks checks={row.checks} now={now} />
      </div>
      <div className="border-b px-6 pt-5 pb-6 empty:hidden">
        <CI pr={row.pr} notes={loaded.notes ?? []} />
      </div>
      <div className="border-b px-6 pt-5 pb-6 empty:hidden">
        <PRComments taskId={row.id} notes={loaded.notes ?? []} now={now} />
      </div>
      <div className="border-b px-6 pt-5 pb-6 empty:hidden">
        <Notes notes={loaded.notes ?? []} now={now} />
      </div>
      <div className="px-6 pb-6 empty:hidden">
        <Links taskId={row.id} links={loaded.links ?? []} oKey={!cards.some((c) => c.type === "close")} />
        <Gallery taskId={row.id} docs={loaded.docs ?? []} threads={loaded.threads ?? []} />
        <DocList taskId={row.id} docs={loaded.docs ?? []} threads={loaded.threads ?? []} />
        <HiddenDocs taskId={row.id} docs={loaded.docs ?? []} />
      </div>
    </>
  );
}

// ActionColumn is the task: its header and brief, then at the bottom what it
// asks of Ben, its open cards over the bar where the active card's actions are
// pinned, each saying what it does.
function ActionColumn({ row, detail, now, cards, activeId, notice, term, onActivate, onAnswer, onDecided, watched, onApproved, onClosing, header, children }: Props & { header: ReactNode; children: ReactNode }) {
  const [bar, setBar] = useState<HTMLElement | null>(null);
  const [confirming, setConfirming] = useState(false);
  const [promoting, setPromoting] = useState(false);
  const [planning, setPlanning] = useState(false);
  const active = cards.find((r) => r.id === activeId) ?? cards[0];
  // [ and ] move between the task's cards, so one sitting below is reachable;
  // { and } are the terminal tabs'.
  const sections = useRef(new Map<string, HTMLElement>());
  useKeys((e) => {
    if (cards.length < 2 || (e.key !== "[" && e.key !== "]")) return false;
    const next = cards[(cards.indexOf(active) + (e.key === "]" ? 1 : cards.length - 1)) % cards.length];
    onActivate(next.id);
    sections.current.get(next.id)?.scrollIntoView({ block: "nearest" });
    return true;
  });
  const need = useBastionNeed(row.id);
  const closes = row.kind === "chat" || ((row.kind === "task" || row.kind === "plan") && row.stage !== "closed");
  const closeShown = closes && cards.length === 0 && !need;
  const watching = watched?.task_id === row.id && !cards.some((c) => c.id === watched.id) ? watched : null;
  const acting = cards.length > 0 || row.state === "needs you" || closeShown || need !== null || notice !== null || promoting || planning;
  return (
    <BarTarget.Provider value={bar}>
      <div className="no-scrollbar flex min-h-0 flex-1 flex-col overflow-y-auto">
        {header}
        {children}
        {/* The open cards sit on the action bar, so what a card says stays beside its actions. */}
        <div className="sticky bottom-0 mt-auto flex shrink-0 flex-col bg-background">
          <div className="no-scrollbar max-h-[50vh] overflow-y-auto empty:hidden">
            {watching && <Watching key={watching.id} request={watching} term={term} onAnswer={onAnswer} />}
            {cards.map((r) => (
              <section
                key={r.id}
                ref={(el) => {
                  if (el) sections.current.set(r.id, el);
                  else sections.current.delete(r.id);
                }}
                aria-current={(cards.length > 1 && r === active) || undefined}
                onClick={() => onActivate(r.id)}
                className={cn(
                  "border-t px-6 pt-5 pb-6",
                  cards.length > 1 && r === active && "shadow-[inset_2px_0_0_var(--color-blue-500)]",
                  r === active && r.type === "question" && "hidden",
                )}
              >
                <p className="mb-2 flex items-center gap-2 text-meta text-muted-foreground">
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
          </div>
          {acting && (
            <div className="shrink-0 border-t bg-gray-50 dark:bg-[color-mix(in_srgb,white_3%,var(--color-background))]">
              <Grow className="px-6 py-3.5">
              {notice && <ErrorText className="mt-0 mb-2">Not sent: {notice}</ErrorText>}
              {cards.length > 1 && !confirming && !planning && <p className="mb-2 text-meta text-muted-foreground">Answering {cards.indexOf(active) + 1} of {cards.length}; [ and ] switch cards</p>}
              {need && <TaskBastion need={need} />}
              {active?.type === "question" && !confirming && !planning && (
                <p className="mb-2 flex items-center gap-2 text-meta text-muted-foreground">
                  <TypeIcon type="question" className="size-3.5" />
                  {cardLabels.question} · {age(active.created_at, now)}
                </p>
              )}
              {cards.length === 0 && !need && row.state === "needs you" && <p className={cn("text-note", closeShown && "mb-2.5")}>Needs you: {row.reason}</p>}
              {row.kind === "chat" && (
                <div className={cn("empty:hidden", !promoting && closeShown && "mb-2.5")}>
                  <ChatActions key={row.id} row={row} shown={cards.length === 0 && !need && !confirming} onPromoting={setPromoting} />
                </div>
              )}
              {closes && !promoting && !planning && (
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
              <div ref={setBar} className={cn((confirming || planning) && "hidden")} />
              {row.kind === "task" && (
                <div className={cn("empty:hidden", !planning && "mt-2.5")}>
                  <MakePlan key={row.id} row={row} shown={!need && !confirming} onOpen={setPlanning} />
                </div>
              )}
              </Grow>
            </div>
          )}
        </div>
      </div>
    </BarTarget.Provider>
  );
}
