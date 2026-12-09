import { type RefObject, useEffect, useRef, useState } from "react";
import type { Answer, Request, RunRequest, Session, TaskDetail } from "../api";
import { isDown, isUp, useKeys } from "../keys";
import { Question } from "../requests/Question";
import { Review } from "../requests/Review";
import { type TermTab, TerminalPane } from "../terminal/TerminalPane";
import { age } from "../time";
import { Brief } from "./Brief";

interface Props {
  detail: TaskDetail;
  now: number;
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
const termTabKeys: Record<string, TermTab> = { s: "session", h: "shell" };

export function Task({ detail, now, onBack, onAnswer }: Props) {
  const { task, brief } = detail;
  const requests = oldestFirst(task.requests);
  const session = mainSession(detail.sessions);
  const [termOpen, setTermOpen] = useState(false);
  const [termTab, setTermTab] = useState<TermTab>("session");
  const [termFocus, setTermFocus] = useState(0);
  const [activeId, setActiveId] = useState<string | null>(null);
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
          <Brief brief={brief} />
          {requests.length > 0 && <Requests requests={requests} active={active} activeRef={activeRef} onAnswer={onAnswer} />}
        </div>
        {termOpen &&
          (session ? (
            <TerminalPane sessionId={session.id} tab={termTab} focusRequest={termFocus} onTab={showTerm} />
          ) : (
            <section className="term-pane empty">This task has no live session to attach to.</section>
          ))}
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
  onAnswer: (request: Request, a: Answer) => Promise<void>;
}

function Requests({ requests, active, activeRef, onAnswer }: RequestsProps) {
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
            <Card request={r} active={isActive} submit={(a) => onAnswer(r, a)} />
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
    case "run":
      return (
        <>
          <p className="card-text">{(request.payload as RunRequest).reason}</p>
          <p className="card-context">
            Approve it in a terminal with <code>hopper up approve {request.id}</code>.
          </p>
        </>
      );
    default:
      return <p className="card-text">{request.title}</p>;
  }
}
