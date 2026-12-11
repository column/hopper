import { useState } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { Kbd } from "@/components/ui/kbd";
import { cn } from "@/lib/utils";
import type { Request, ReviewItem, Review as ReviewShape, Thread } from "~/api/client";
import { useTask } from "~/api/queries";
import { BarRow, InBar } from "~/components/action/bar";
import { AppLinks } from "~/components/task/Links";
import { useKeys } from "~/lib/keys";
import { Markdown } from "~/review/Blocks";
import { Action, BarActions, optionClass, Status, type Submit, TextBox, useSend } from "./common";
import { approval, commentsChoice, diffDoc, draftCount, forBenText, nextIsForBen, readyOptions, redirect, stageTitle } from "./reviewing";

interface Props {
  request: Request;
  active: boolean;
  submit: Submit;
}

// Review is a card for Ben to approve, comment on or send back: an overview,
// the agent's summary, then what to look at. A doc opens in the middle pane,
// where Ben drafts comments on its lines; the card sends them.
export function Review({ request, active, submit }: Props) {
  const r = request.payload as ReviewShape;
  const [redirecting, setRedirecting] = useState(false);
  const { sending, error, send } = useSend(submit);
  const navigate = useNavigate();
  const detail = useTask(request.task_id).data;
  const threads = detail?.threads ?? [];
  const diff = diffDoc(r.items ?? [], detail?.docs ?? []);
  const drafts = draftCount(threads);
  const approve = () => void send({ option: 1 });
  const sendComments = () => void send({ option: 2 });
  const yes = approval(r, drafts);
  const no = redirect(r, detail?.task.settings?.agent_review ?? true);
  const comments = commentsChoice(r, drafts);
  // An agent's ready card offers its own options, numbered; an older card
  // approves or sends comments.
  const options = readyOptions(r, drafts);
  const offered = (r.options?.length ?? 0) > 0;
  // A plan has docs to read but no diff.
  const hasDiff = detail?.task.kind !== "plan";

  useKeys((e) => {
    if (!active || sending || redirecting) return false;
    if (offered) {
      // a and s keep approving and sending comments, as on older cards.
      const chosen = options.find(
        (o) => String(o.option) === e.key || (e.key === "a" && (o.action === "land" || o.action === "pr" || o.action === "approve")) || (e.key === "s" && o.action === "comments"),
      );
      if (chosen) {
        void send({ option: chosen.option });
        return true;
      }
    } else if (e.key === "a") {
      approve();
      return true;
    }
    if (e.key === "r") {
      setRedirecting(true);
      return true;
    }
    if (e.key === "v" && hasDiff) {
      navigate(`/tasks/${encodeURIComponent(request.task_id)}/review`);
      return true;
    }
    if (e.key === "s" && drafts > 0 && !offered) {
      sendComments();
      return true;
    }
    return false;
  });

  const heading = overview(r, request.raised_by);
  return (
    <div>
      {heading && <p className="mb-1 text-meta text-muted-foreground">{heading}</p>}
      <Markdown text={r.summary} className="text-body font-medium" />
      {r.next && nextIsForBen(r.next) && (
        <p className="mt-1.5 text-note whitespace-pre-wrap text-muted-foreground [overflow-wrap:anywhere]">
          For you: <span className="text-foreground">{forBenText(r.next)}</span>
        </p>
      )}
      <AppLinks taskId={request.task_id} links={detail?.links} />
      {r.items && r.items.length > 0 && (
        <ol className="mt-3 grid grid-cols-[minmax(0,1fr)] gap-2">
          {r.items.map((it, i) => (
            <Item key={i} item={it} taskId={request.task_id} threads={threads} diffKey={it.doc_id === diff} />
          ))}
        </ol>
      )}
      {hasDiff && !r.items?.some((it) => it.doc_id === diff) && (
        <p className="mt-2 text-meta text-muted-foreground">
          <Kbd>v</Kbd> reviews the diff in Crit
        </p>
      )}
      {active && (
        <InBar>
          {redirecting && !sending ? (
            <TextBox
              label={r.stage === "ben" ? "Your note for the coder: what to change, or go ahead" : r.checkpoint === "before_pr" ? "What should change before the PR? Your note goes to the coder" : "Your note for the agent: what to do instead"}
              onCancel={() => setRedirecting(false)}
              onSend={(text) => {
                setRedirecting(false);
                void send({ text });
              }}
            />
          ) : (
            <BarActions>
              {offered &&
                options.map((o, i) => (
                  <BarRow
                    key={o.option}
                    button={
                      <Action
                        keyLabel={String(o.option)}
                        label={o.label}
                        primary={o.action === "comments" || (drafts === 0 && i === 0)}
                        disabled={sending}
                        className={optionClass}
                        onClick={() => void send({ option: o.option })}
                      />
                    }
                  >
                    {o.does}
                  </BarRow>
                ))}
              {!offered && drafts > 0 && (
                <BarRow button={<Action keyLabel="s" label={comments.label} primary disabled={sending} onClick={sendComments} />}>{comments.does}</BarRow>
              )}
              {!offered && (
                <BarRow button={<Action keyLabel="a" label={yes.label} primary={drafts === 0} disabled={sending} onClick={approve} />}>{yes.does}</BarRow>
              )}
              <BarRow button={<Action keyLabel="r" label={no.label} disabled={sending} onClick={() => setRedirecting(true)} />}>{no.does}</BarRow>
            </BarActions>
          )}
          <Status sending={sending} error={error} />
        </InBar>
      )}
    </div>
  );
}

function overview(r: ReviewShape, raisedBy: Request["raised_by"]): string {
  const parts: string[] = [];
  const staged = stageTitle(r.stage);
  if (staged) {
    parts.push(staged);
    if (r.round) parts.push(`round ${r.round} of your review`);
  } else if (r.checkpoint === "before_pr") {
    parts.push(r.lands ? "Before landing on main" : "Before the PR");
    if (r.round) parts.push(`round ${r.round} of your review`);
  } else if (raisedBy !== "daemon") {
    // The card's header already says Review.
    parts.push("The agent asks for your review");
  }
  const n = r.items?.length ?? 0;
  if (n > 0) parts.push(`${n} item${n === 1 ? "" : "s"}`);
  return parts.join(" · ");
}

// Item is one thing to look at. The diff opens in Crit, right of the queue,
// with its raw file a link away; another doc opens in the middle pane. The card
// says how many threads it has.
function Item({ item, taskId, threads, diffKey }: { item: ReviewItem; taskId: string; threads: Thread[]; diffKey: boolean }) {
  const { docId } = useParams();
  const title = item.title || item.url || item.kind;
  const on = item.doc_id ? threads.filter((t) => t.doc_id === item.doc_id) : [];
  const drafts = draftCount(on);
  const open = item.doc_id !== undefined && item.doc_id === docId;
  return (
    <li className={cn("min-w-0 rounded-md border bg-gray-25 px-2.5 py-2 text-note dark:bg-white/[0.02]", open && "border-blue-500")}>
      <div className="flex items-baseline gap-2">
        <span className="font-mono text-meta text-muted-foreground">{item.kind}</span>
        {item.doc_id ? (
          <Link
            to={diffKey ? `/tasks/${encodeURIComponent(taskId)}/review` : `/tasks/${encodeURIComponent(taskId)}/docs/${encodeURIComponent(item.doc_id)}`}
            className="min-w-0 font-medium text-blue-600 hover:underline [overflow-wrap:anywhere] dark:text-blue-300"
          >
            {title}
          </Link>
        ) : item.url ? (
          <a className="min-w-0 font-medium text-blue-600 hover:underline [overflow-wrap:anywhere] dark:text-blue-300" href={item.url} target="_blank" rel="noreferrer noopener">
            {title}
          </a>
        ) : (
          <strong className="min-w-0 font-medium [overflow-wrap:anywhere]">{title}</strong>
        )}
        {diffKey && <Kbd className="shrink-0">v</Kbd>}
        {diffKey && item.doc_id && (
          <a
            className="shrink-0 text-meta text-muted-foreground hover:underline"
            href={`/api/docs/${encodeURIComponent(item.doc_id)}/raw`}
            target="_blank"
            rel="noreferrer"
          >
            Raw
          </a>
        )}
        {on.length > 0 && (
          <span className="ml-auto text-meta whitespace-nowrap text-muted-foreground">
            {on.length === 1 ? "1 thread" : `${on.length} threads`}
            {drafts > 0 && `, ${drafts} draft${drafts === 1 ? "" : "s"}`}
          </span>
        )}
      </div>
      {item.url && item.url !== title && (
        <a className="mt-1 block text-meta text-blue-600 hover:underline [overflow-wrap:anywhere] dark:text-blue-300" href={item.url} target="_blank" rel="noreferrer noopener">
          {item.url}
        </a>
      )}
    </li>
  );
}
