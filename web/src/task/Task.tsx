import { type RefObject, useEffect, useRef, useState } from "react";
import type { Answer, Request, Session, TaskDetail } from "../api";
import { isDown, isUp, useKeys } from "../keys";
import { Question } from "../requests/Question";
import { Review } from "../requests/Review";
import { type OutputTarget, Run } from "../requests/Run";
import { type TermTab, TerminalPane } from "../terminal/TerminalPane";
import { age } from "../time";
import { Brief } from "./Brief";
import { Runs } from "./Runs";

interface Props {
  detail: TaskDetail;
  now: number;
  // Bumped whenever a run on this laptop changes.
  runsTick: number;
  onBack: () => void;
  onAnswer: (request: Request, a: Answer) => Promise<void>;
}

function oldestFirst(requests: Request[]) {
  return [...requests].sort((a, b) => Date.parse(a.created_at) - Date.parse(b.created_at));
}

// The terminal attaches to the newest live main session; the daemon lists only live ones.
function mainSession(sessions: Session[]): Session | undefined {
  return sessions.filter((s) => s.role === "main").sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at))[0];
}

const termToggleKey = "`";
const termTabKeys: Record<string, TermTab> = { s: "session", h: "shell", o: "output" };

function sameTarget(a: OutputTarget | null, b: OutputTarget) {
  return a !== null && a.runId === b.runId && a.step === b.step;
}

export function Task({ detail, now, runsTick, onBack, onAnswer }: Props) {
  const { task, brief } = detail;
  const requests = oldestFirst(task.requests);
  const session = mainSession(detail.sessions);
  const [termOpen, setTermOpen] = useState(false);
  const [termTab, setTermTab] = useState<TermTab>("session");
  const [termFocus, setTermFocus] = useState(0);
  const [activeId, setActiveId] = useState<string | null>(null);
  const [output, setOutput] = useState<OutputTarget | null>(null);
  const active = requests.find((r) => r.id === activeId) ?? requests[0];
  const activeRef = useRef<HTMLElement>(null);

  useEffect(() => {
    activeRef.current?.scrollIntoView({ block: "nearest" });
  }, [active?.id]);

  const showTerm = (tab: TermTab) => {
    setTermOpen(true);
    setTermTab(tab);
    setTermFocus((n) => n + 1);
  };

  const showOutput = (target: OutputTarget) => {
    setOutput(target);
    showTerm("output");
  };

  // A step starting moves the pane to its output, once.
  const onExecuting = (target: OutputTarget) => {
    if (!sameTarget(output, target)) showOutput(target);
  };

  useKeys((e) => {
    if (e.key === "Escape") {
      onBack();
      return true;
    }
    if (e.key === termToggleKey) {
      if (termOpen) setTermOpen(false);
      else showTerm(termTab);
      return true;
    }
    if (Object.hasOwn(termTabKeys, e.key)) {
      showTerm(termTabKeys[e.key]);
      return true;
    }
    if (requests.length < 2 || !active) return false;
    const i = requests.indexOf(active);
    if (isDown(e)) {
      setActiveId(requests[Math.min(i + 1, requests.length - 1)].id);
      return true;
    }
    if (isUp(e)) {
      setActiveId(requests[Math.max(i - 1, 0)].id);
      return true;
    }
    return false;
  });

  return (
    <article className={termOpen ? "task with-term" : "task"}>
      <header className="task-head">
        <h1>{task.title}</h1>
        <p className={`task-state state-${task.state.replace(" ", "-")}`}>
          {requests.length > 0 ? task.state : `${task.state} · ${task.reason}`} · {age(task.since, now)}
        </p>
      </header>
      <div className={termOpen ? "task-body with-term" : requests.length > 0 ? "task-body split" : "task-body"}>
        <div className="task-side">
          <div className="task-info">
            <Brief brief={brief} />
            <Runs
              taskId={task.id}
              openIds={requests.filter((r) => r.type === "run").map((r) => r.id)}
              runsTick={runsTick}
              now={now}
              onOpen={showOutput}
              onExecuting={onExecuting}
            />
          </div>
          {requests.length > 0 && (
            <Requests
              requests={requests}
              active={active}
              activeRef={activeRef}
              runsTick={runsTick}
              onAnswer={onAnswer}
              onExecuting={onExecuting}
              onOpen={showOutput}
            />
          )}
        </div>
        {termOpen && <TerminalPane sessionId={session?.id} tab={termTab} output={output} focusRequest={termFocus} onTab={showTerm} />}
      </div>
      <p className="hint">
        {requests.length > 1 ? "j/k move between requests · " : ""}
        {termOpen ? "" : "` terminal · "}esc back to the queue
      </p>
    </article>
  );
}

interface RequestsProps {
  requests: Request[];
  active: Request | undefined;
  activeRef: RefObject<HTMLElement | null>;
  runsTick: number;
  onAnswer: (request: Request, a: Answer) => Promise<void>;
  onExecuting: (target: OutputTarget) => void;
  onOpen: (target: OutputTarget) => void;
}

function Requests({ requests, active, activeRef, runsTick, onAnswer, onExecuting, onOpen }: RequestsProps) {
  return (
    <section className="requests">
      {requests.map((r) => {
        const isActive = r === active;
        return (
          <section
            key={r.id}
            ref={isActive ? activeRef : undefined}
            className={`card${isActive ? " active" : ""}`}
            aria-current={isActive}
          >
            {r.type === "run" ? (
              <Run request={r} active={isActive} runsTick={runsTick} onExecuting={onExecuting} onOpen={onOpen} />
            ) : (
              <Card request={r} active={isActive} submit={(a) => onAnswer(r, a)} />
            )}
          </section>
        );
      })}
    </section>
  );
}

function Card({ request, active, submit }: { request: Request; active: boolean; submit: (a: Answer) => Promise<void> }) {
  switch (request.type) {
    case "question":
      return <Question request={request} active={active} submit={submit} />;
    case "review":
      return <Review request={request} active={active} submit={submit} />;
    default:
      return <p className="card-text">{request.title}</p>;
  }
}
