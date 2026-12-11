import { FileText } from "lucide-react";
import { Link } from "react-router";
import { cn } from "@/lib/utils";
import type { Doc, PlanSuggestion, PlanTicket, PlanView } from "~/api/client";
import { ErrorText } from "~/components/requests/common";
import { age } from "~/lib/time";
import { suggestionHeading, suggestionState, ticketCounts, ticketStatus } from "./plan";

const toneText = { plain: "text-muted-foreground", good: "text-green-700 dark:text-green-400", warn: "text-amber-700 dark:text-amber-400", bad: "text-red-600" };

// Plan is a plan's own part of its page: its plan doc and tickets doc, why
// its last filing failed, every ticket under it with where its work is, and
// its changelog.
export function Plan({ taskId, plan, docs, now }: { taskId: string; plan: PlanView; docs: Doc[]; now: number }) {
  const doc = (id?: string) => (id ? docs.find((d) => d.id === id) : undefined);
  const planDoc = doc(plan.doc_id);
  const ticketsDoc = doc(plan.tickets_doc_id);
  const retroDoc = doc(plan.retro_doc_id);
  const suggestions = plan.suggestions ?? [];
  return (
    <div className="grid gap-5">
      {(planDoc || ticketsDoc || retroDoc) && (
        <ul className="grid gap-1 text-note">
          {planDoc && <DocLink taskId={taskId} doc={planDoc} label="Plan doc" />}
          {ticketsDoc && <DocLink taskId={taskId} doc={ticketsDoc} label="Tickets" />}
          {retroDoc && <DocLink taskId={taskId} doc={retroDoc} label="Retro" />}
        </ul>
      )}
      {plan.filing_error && <ErrorText className="mt-0">Filing failed: {plan.filing_error}</ErrorText>}
      {plan.tickets.length > 0 && (
        <div>
          <h3 className="mb-1.5 text-meta text-muted-foreground">Tickets · {ticketCounts(plan.tickets)}</h3>
          <ul className="grid gap-2.5 text-note">
            {plan.tickets.map((t) => (
              <Ticket key={t.identifier} t={t} />
            ))}
          </ul>
        </div>
      )}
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

function DocLink({ taskId, doc, label }: { taskId: string; doc: Doc; label: string }) {
  return (
    <li className="flex min-w-0 items-baseline gap-2">
      <FileText className="relative top-[2px] size-3.5 shrink-0 text-gray-400" strokeWidth={1.5} />
      <span className="shrink-0 text-muted-foreground">{label}</span>
      <Link
        to={`/tasks/${encodeURIComponent(taskId)}/docs/${encodeURIComponent(doc.id)}`}
        className="truncate text-blue-600 underline-offset-2 hover:underline dark:text-blue-300"
      >
        {doc.title || doc.id}
      </Link>
    </li>
  );
}

// Ticket is one ticket under the plan: its identifier, opening its task once
// it has one, its title, where its work is, and how it is ordered.
function Ticket({ t }: { t: PlanTicket }) {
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
          <Link to={`/tasks/${encodeURIComponent(t.task_id)}`} className={cn("shrink-0 tabular-nums", link)}>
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
            {status.label}
          </a>
        ) : (
          <span className={cn("ml-auto shrink-0 text-meta", toneText[status.tone])}>{status.label}</span>
        )}
      </div>
      {order.length > 0 && <p className="text-meta text-muted-foreground">{order.join(" · ")}</p>}
      {t.pause_reason && <p className="text-meta text-amber-700 [overflow-wrap:anywhere] dark:text-amber-400">Paused: {t.pause_reason}</p>}
    </li>
  );
}

// Suggestion is one ticket's proposal to the plan: what, why, and where it
// stands with Ben.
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
    </li>
  );
}
