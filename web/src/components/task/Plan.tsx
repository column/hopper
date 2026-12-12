import { useQueryClient } from "@tanstack/react-query";
import { ChevronRight, FileText } from "lucide-react";
import { useState } from "react";
import { Link } from "react-router";
import { cn } from "@/lib/utils";
import { type Decided, type Doc, type PlanSuggestion, type PlanTicket, type PlanView, setPlanAuto } from "~/api/client";
import { keys } from "~/api/queries";
import { taskPath } from "~/components/home/home";
import { PlanGlyph } from "~/components/home/TaskGlyph";
import { ErrorText } from "~/components/requests/common";
import { age } from "~/lib/time";
import { decidedCard, decidedWhere, planPending, stepCounts, suggestionHeading, suggestionState, ticketLine, ticketStatus, verdictLabel } from "./plan";

const toneText = { plain: "text-muted-foreground", good: "text-green-700 dark:text-green-400", warn: "text-amber-700 dark:text-amber-400", bad: "text-red-600" };

// Plan is a plan's own part of its page: its plan doc and tickets doc, why
// its last filing failed, every ticket under it with where its work is, and
// its changelog.
// On the plan page (onPage), the auto mode and the tickets are its own.
export function Plan({ taskId, plan, docs, now, open, onPage = false }: { taskId: string; plan: PlanView; docs: Doc[]; now: number; open: boolean; onPage?: boolean }) {
  const doc = (id?: string) => (id ? docs.find((d) => d.id === id) : undefined);
  const planDoc = doc(plan.doc_id);
  const ticketsDoc = doc(plan.tickets_doc_id);
  const retroDoc = doc(plan.retro_doc_id);
  const suggestions = plan.suggestions ?? [];
  return (
    <div className="grid gap-5">
      {open && !onPage && <AutoMode taskId={taskId} on={plan.auto} />}
      {(planDoc || ticketsDoc || retroDoc) && (
        <ul className="grid gap-1 text-note">
          {planDoc && <DocLink taskId={taskId} doc={planDoc} label="Plan doc" />}
          {ticketsDoc && <DocLink taskId={taskId} doc={ticketsDoc} label="Tickets" />}
          {retroDoc && <DocLink taskId={taskId} doc={retroDoc} label="Retro" />}
        </ul>
      )}
      {plan.filing_error && <ErrorText className="mt-0">Filing failed: {plan.filing_error}</ErrorText>}
      {plan.tickets.length > 0 && !onPage && (
        <div>
          <h3 className="mb-1.5 text-meta text-muted-foreground">
            Tickets · {[stepCounts(plan.steps), planPending(plan.tickets, now)].filter(Boolean).join(" · ")}
          </h3>
          <ul className="grid gap-2.5 text-note">
            {plan.tickets.map((t) => (
              <Ticket key={t.identifier} t={t} now={now} />
            ))}
          </ul>
        </div>
      )}
      <DecidedForYou rows={plan.decided ?? []} now={now} />
      {suggestions.length > 0 && (
        <div>
          <h3 className="mb-1.5 text-meta text-muted-foreground">Suggestions</h3>
          <ul className="grid gap-2.5 text-note">
            {suggestions.map((sg) => (
              <Suggestion key={sg.id} sg={sg} now={now} />
            ))}
          </ul>
        </div>
      )}
      {plan.changes.length > 0 && (
        <div>
          <h3 className="mb-1.5 text-meta text-muted-foreground">Changes</h3>
          <ol className="grid gap-1 text-note">
            {[...plan.changes].reverse().map((c) => (
              <li key={`${c.at}-${c.note}`} className="flex min-w-0 gap-2">
                <span className="w-8 shrink-0 text-meta text-muted-foreground tabular-nums">{age(c.at, now)}</span>
                <span className="min-w-0 [overflow-wrap:anywhere]">{c.note}</span>
              </li>
            ))}
          </ol>
        </div>
      )}
    </div>
  );
}

// AutoMode is Ben's switch for the plan's auto mode: on, the planner decides
// suggestions itself and records why in the changelog.
// short leaves out what each mode does, kept in the switch's title.
export function AutoMode({ taskId, on, short = false }: { taskId: string; on: boolean; short?: boolean }) {
  const client = useQueryClient();
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");
  const flip = async () => {
    setSending(true);
    setError("");
    try {
      await setPlanAuto(taskId, !on);
      await client.invalidateQueries({ queryKey: keys.task(taskId) });
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setSending(false);
    }
  };
  const shown = sending ? !on : on;
  const says = shown
    ? "The planner decides suggestions and pauses itself, with its reasons in the changes. A change to a D-n decision still comes to you."
    : "Suggestions and pauses come to you on a card.";
  return (
    <div>
      <button
        type="button"
        role="switch"
        aria-checked={shown}
        title={short ? says : undefined}
        disabled={sending}
        onClick={() => void flip()}
        className="-mx-1.5 flex items-center gap-2 rounded px-1.5 py-1 text-left text-note hover:bg-gray-100 disabled:cursor-wait dark:hover:bg-white/[0.06]"
      >
        <span className={cn("relative h-3.5 w-6 shrink-0 rounded-full transition-colors", shown ? "bg-blue-500" : "bg-gray-200 dark:bg-white/15")} aria-hidden>
          <span className={cn("absolute top-0.5 size-2.5 rounded-full bg-white transition-[left]", shown ? "left-3" : "left-0.5")} />
        </span>
        <span className={cn(!shown && "text-muted-foreground")}>Auto mode</span>
      </button>
      {!short && <p className="text-meta text-muted-foreground">{says}</p>}
      {error && <ErrorText>{error}</ErrorText>}
    </div>
  );
}

function DocLink({ taskId, doc, label }: { taskId: string; doc: Doc; label: string }) {
  return (
    <li className="flex min-w-0 items-baseline gap-2">
      <FileText className="relative top-[2px] size-3.5 shrink-0 text-gray-400" strokeWidth={1.5} />
      <span className="shrink-0 text-muted-foreground">{label}</span>
      <Link
        to={`/plans/${encodeURIComponent(taskId)}/docs/${encodeURIComponent(doc.id)}`}
        className="truncate text-blue-600 underline-offset-2 hover:underline dark:text-blue-300"
      >
        {doc.title || doc.id}
      </Link>
    </li>
  );
}

// Ticket is one ticket under the plan: its identifier, opening its task once
// it has one, its title, where its work is, and how it is ordered.
export function Ticket({ t, now }: { t: PlanTicket; now: number }) {
  const status = ticketStatus(t);
  const order = [
    ...(t.blocked_by.length > 0 ? [`Blocked by ${t.blocked_by.join(", ")}`] : []),
    ...(t.blocks.length > 0 ? [`Blocks ${t.blocks.join(", ")}`] : []),
  ];
  const link = "text-blue-600 underline-offset-2 hover:underline dark:text-blue-300";
  return (
    <li className="grid min-w-0 gap-0.5">
      <div className="flex min-w-0 items-baseline gap-2">
        {t.task_id ? (
          <Link to={taskPath(encodeURIComponent(t.task_id), !!t.plan)} className={cn("flex shrink-0 items-center gap-1 tabular-nums", link)}>
            {t.plan && <PlanGlyph />}
            {t.identifier}
          </Link>
        ) : t.url ? (
          <a href={t.url} target="_blank" rel="noreferrer" className={cn("shrink-0 tabular-nums", link)}>
            {t.identifier}
          </a>
        ) : (
          <span className="shrink-0 tabular-nums">{t.identifier}</span>
        )}
        <span className="min-w-0 truncate">{t.title}</span>
        {t.pr_url ? (
          <a href={t.pr_url} target="_blank" rel="noreferrer" className={cn("ml-auto shrink-0 text-meta", toneText[status.tone])}>
            {ticketLine(t, now)}
          </a>
        ) : (
          <span className={cn("ml-auto shrink-0 text-meta", toneText[status.tone])}>{ticketLine(t, now)}</span>
        )}
      </div>
      {order.length > 0 && <p className="text-meta text-muted-foreground">{order.join(" · ")}</p>}
      {t.pause_reason && <p className="text-meta text-amber-700 [overflow-wrap:anywhere] dark:text-amber-400">Paused: {t.pause_reason}</p>}
    </li>
  );
}

// Suggestion is one ticket's proposal to the plan: what, why, and where it
// stands: who decided it, how and why.
function Suggestion({ sg, now }: { sg: PlanSuggestion; now: number }) {
  return (
    <li className={cn("grid min-w-0 gap-0.5", sg.decided && "text-muted-foreground")}>
      <div className="flex min-w-0 items-baseline gap-2 text-meta text-muted-foreground">
        <span className="min-w-0 truncate">{suggestionHeading(sg)}</span>
        <span className="ml-auto shrink-0">
          {suggestionState(sg)} · {age(sg.at, now)}
        </span>
      </div>
      <p className="[overflow-wrap:anywhere]">{sg.what}</p>
      <p className="text-meta text-muted-foreground [overflow-wrap:anywhere]">Why: {sg.why}</p>
      {sg.reason && <p className="text-meta text-muted-foreground [overflow-wrap:anywhere]">{verdictLabel(sg)}: {sg.reason}</p>}
    </li>
  );
}

// DecidedForYou is every card of the plan and its tickets that hopper
// answered for Ben, and every suggestion the planner decided, newest first:
// what he reads after a night in auto mode. It starts open when there is
// anything to read.
function DecidedForYou({ rows, now }: { rows: Decided[]; now: number }) {
  const [open, setOpen] = useState(rows.length > 0);
  const link = "text-blue-600 underline-offset-2 hover:underline dark:text-blue-300";
  return (
    <div>
      <button
        type="button"
        aria-expanded={open}
        disabled={rows.length === 0}
        onClick={() => setOpen(!open)}
        className="mb-1.5 flex items-center gap-1 text-meta text-muted-foreground enabled:hover:text-foreground"
      >
        <ChevronRight className={cn("size-3.5 transition-transform", open && "rotate-90")} aria-hidden />
        Decided for you · {rows.length}
      </button>
      {open && rows.length > 0 && (
        <ol className="grid gap-2.5 text-note">
          {rows.map((d) => (
            <li key={d.request_id ?? `${d.at}-${d.asked}`} className="grid min-w-0 gap-0.5">
              <div className="flex min-w-0 items-baseline gap-2 text-meta text-muted-foreground">
                <Link to={d.link} className={cn("shrink-0 tabular-nums", link)}>
                  {decidedWhere(d)}
                </Link>
                <span className="min-w-0 truncate">{decidedCard(d)}</span>
                <span className="ml-auto shrink-0 tabular-nums">{age(d.at, now)}</span>
              </div>
              <p className="[overflow-wrap:anywhere]">{d.asked}</p>
              <p className="text-meta text-muted-foreground [overflow-wrap:anywhere]">Chose: {d.chose}</p>
            </li>
          ))}
        </ol>
      )}
    </div>
  );
}
