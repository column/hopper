import { useQueryClient } from "@tanstack/react-query";
import { ChevronRight, FileText } from "lucide-react";
import { type ReactNode, useState } from "react";
import { Link } from "react-router";
import { cn } from "@/lib/utils";
import { type Decided, type Doc, type PlanSuggestion, type PlanTicket, type PlanView, setPlanAuto } from "~/api/client";
import { keys } from "~/api/queries";
import { taskPath } from "~/components/home/home";
import { PlanGlyph } from "~/components/home/TaskGlyph";
import { ErrorText } from "~/components/requests/common";
import { age } from "~/lib/time";
import { decidedCard, decidedWhere, suggestionHeading, suggestionState, ticketLine, ticketStatus, verdictLabel } from "~/components/task/plan";
import { planDocs } from "./since";

const toneText = { plain: "text-muted-foreground", good: "text-green-700 dark:text-green-400", warn: "text-amber-700 dark:text-amber-400", bad: "text-red-600" };

// PlanDoc is the plan doc section of the plan's page, below everything Ben
// acts on: the plan doc and its earlier revisions, the tickets doc, the
// retro, why the last filing failed, the changelog, the suggestions, and
// everything hopper decided for Ben.
export function PlanDoc({ taskId, plan, docs, now }: { taskId: string; plan: PlanView; docs: Doc[]; now: number }) {
  const doc = (id?: string) => (id ? docs.find((d) => d.id === id) : undefined);
  const [current, ...revisions] = planDocs(plan, docs);
  const ticketsDoc = doc(plan.tickets_doc_id);
  const retroDoc = doc(plan.retro_doc_id);
  const suggestions = plan.suggestions ?? [];
  const decided = plan.decided ?? [];
  return (
    <div className="grid gap-5">
      <h3 className="text-body font-medium">Plan doc</h3>
      {(current || ticketsDoc || retroDoc) && (
        <ul className="grid gap-1 text-note">
          {current && <DocLink taskId={taskId} doc={current} label="Plan doc" />}
          {revisions.map((r, i) => (
            <DocLink key={r.id} taskId={taskId} doc={r} label={`Revision ${revisions.length - i}`} muted when={age(r.created_at, now)} />
          ))}
          {ticketsDoc && <DocLink taskId={taskId} doc={ticketsDoc} label="Tickets" />}
          {retroDoc && <DocLink taskId={taskId} doc={retroDoc} label="Retro" />}
        </ul>
      )}
      {!current && !ticketsDoc && !retroDoc && <p className="text-note text-muted-foreground">No plan doc yet.</p>}
      {plan.filing_error && <ErrorText className="mt-0">Filing failed: {plan.filing_error}</ErrorText>}
      {plan.changes.length > 0 && (
        <Fold label="Changes" count={plan.changes.length} startOpen={false}>
          <ol className="grid gap-1 text-note">
            {[...plan.changes].reverse().map((c) => (
              <li key={`${c.at}-${c.note}`} className="flex min-w-0 gap-2">
                <span className="w-8 shrink-0 text-meta text-muted-foreground tabular-nums">{age(c.at, now)}</span>
                <span className="min-w-0 [overflow-wrap:anywhere]">{c.note}</span>
              </li>
            ))}
          </ol>
        </Fold>
      )}
      {suggestions.length > 0 && (
        <Fold label="Suggestions" count={suggestions.length} startOpen={suggestions.some((sg) => !sg.decided)}>
          <ul className="grid gap-2.5 text-note">
            {suggestions.map((sg) => (
              <Suggestion key={sg.id} sg={sg} now={now} />
            ))}
          </ul>
        </Fold>
      )}
      {decided.length > 0 && (
        <Fold label="Decided for you" count={decided.length} startOpen={false}>
          <DecidedRows rows={decided} now={now} />
        </Fold>
      )}
    </div>
  );
}

// Fold is a part of the plan doc section that opens in place.
export function Fold({ label, count, startOpen, children }: { label: string; count: number; startOpen: boolean; children: ReactNode }) {
  const [open, setOpen] = useState(startOpen);
  return (
    <div>
      <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="mb-1.5 flex items-center gap-1 text-meta text-muted-foreground hover:text-foreground">
        <ChevronRight className={cn("size-3.5 transition-transform", open && "rotate-90")} aria-hidden />
        {label} <span className="tabular-nums">{count}</span>
      </button>
      {open && children}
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

function DocLink({ taskId, doc, label, muted = false, when }: { taskId: string; doc: Doc; label: string; muted?: boolean; when?: string }) {
  return (
    <li className={cn("flex min-w-0 items-baseline gap-2", muted && "pl-5 text-meta")}>
      {!muted && <FileText className="relative top-[2px] size-3.5 shrink-0 text-gray-400" strokeWidth={1.5} />}
      <span className="shrink-0 text-muted-foreground">{label}</span>
      <Link
        to={`/plans/${encodeURIComponent(taskId)}/docs/${encodeURIComponent(doc.id)}`}
        className="truncate text-blue-600 underline-offset-2 hover:underline dark:text-blue-300"
      >
        {doc.title || doc.id}
      </Link>
      {when && <span className="ml-auto shrink-0 text-muted-foreground tabular-nums">{when}</span>}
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

// DecidedRows is cards of the plan and its tickets that hopper answered for
// Ben, and suggestions the planner decided, newest first: what he reads
// after a night in auto mode.
export function DecidedRows({ rows, now }: { rows: Decided[]; now: number }) {
  const link = "text-blue-600 underline-offset-2 hover:underline dark:text-blue-300";
  return (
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
  );
}
