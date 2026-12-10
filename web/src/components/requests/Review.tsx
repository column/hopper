import { useState } from "react";
import { cn } from "@/lib/utils";
import type { Request, ReviewItem, Review as ReviewShape } from "~/api/client";
import { useDocRaw } from "~/api/queries";
import { BarRow, InBar } from "~/components/action/bar";
import { useKeys } from "~/lib/keys";
import { Action, BarActions, CardText, ErrorText, Status, type Submit, TextBox, useSend } from "./common";
import { approval, type DiffLineKind, diffLineKind, forBenText, nextIsForBen, redirect } from "./reviewing";

interface Props {
  request: Request;
  active: boolean;
  submit: Submit;
}

// Review is a card for Ben to approve or send back: an overview, the agent's
// summary, then what to look at, each item as its raw content.
export function Review({ request, active, submit }: Props) {
  const r = request.payload as ReviewShape;
  const [redirecting, setRedirecting] = useState(false);
  const { sending, error, send } = useSend(submit);
  const approve = () => void send({ option: 1 });
  const yes = approval(r);
  const no = redirect(r);

  useKeys((e) => {
    if (!active || sending || redirecting) return false;
    if (e.key === "a") {
      approve();
      return true;
    }
    if (e.key === "r") {
      setRedirecting(true);
      return true;
    }
    return false;
  });

  return (
    <div>
      <p className="mb-1 text-[12px] text-muted-foreground">{overview(r, request.raised_by)}</p>
      <CardText>{r.summary}</CardText>
      {r.next && nextIsForBen(r.next) && (
        <p className="mt-1.5 text-[13px] whitespace-pre-wrap text-muted-foreground [overflow-wrap:anywhere]">
          For you: <span className="text-foreground">{forBenText(r.next)}</span>
        </p>
      )}
      {r.items && r.items.length > 0 && (
        <ol className="mt-3 grid grid-cols-[minmax(0,1fr)] gap-2">
          {r.items.map((it, i) => (
            <Item key={i} item={it} />
          ))}
        </ol>
      )}
      {active && (
        <InBar>
          {redirecting && !sending ? (
            <TextBox
              label={r.checkpoint === "before_pr" ? "What should change before the PR? Your note goes to the coder" : "Your note for the agent: what to do instead"}
              onCancel={() => setRedirecting(false)}
              onSend={(text) => {
                setRedirecting(false);
                void send({ text });
              }}
            />
          ) : (
            <BarActions>
              <BarRow button={<Action keyLabel="a" label={yes.label} primary disabled={sending} onClick={approve} />}>{yes.does}</BarRow>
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
  if (r.checkpoint === "before_pr") {
    parts.push("Before the PR");
    if (r.round) parts.push(`round ${r.round} of your review`);
  } else {
    parts.push(raisedBy === "daemon" ? "Review" : "The agent asks for your review");
  }
  const n = r.items?.length ?? 0;
  if (n > 0) parts.push(`${n} item${n === 1 ? "" : "s"}`);
  return parts.join(" · ");
}

function Item({ item }: { item: ReviewItem }) {
  const title = item.title || item.url || item.kind;
  return (
    <li className="min-w-0 rounded-md border bg-gray-25 px-2.5 py-2 text-[13px] dark:bg-white/[0.02]">
      <div className="flex items-baseline gap-2">
        <span className="font-mono text-[12px] text-muted-foreground">{item.kind}</span>
        <strong className="min-w-0 font-medium [overflow-wrap:anywhere]">{title}</strong>
        {item.doc_id && (
          <a
            className="ml-auto text-[12px] whitespace-nowrap text-blue-600 hover:underline dark:text-blue-300"
            href={`/api/docs/${encodeURIComponent(item.doc_id)}/raw`}
            target="_blank"
            rel="noreferrer"
          >
            Raw
          </a>
        )}
      </div>
      {item.doc_id ? (
        <DocBody id={item.doc_id} diff={item.kind === "diff"} />
      ) : (
        item.url && (
          <a className="mt-1 block text-[12px] text-blue-600 hover:underline [overflow-wrap:anywhere] dark:text-blue-300" href={item.url} target="_blank" rel="noreferrer">
            {item.url}
          </a>
        )
      )}
    </li>
  );
}

// Past this many lines the card shows the start and points at the raw file.
const shownLines = 2000;

function DocBody({ id, diff }: { id: string; diff: boolean }) {
  const doc = useDocRaw(id);
  if (doc.error) return <ErrorText className="mt-1">{doc.error.message}</ErrorText>;
  if (doc.data === undefined) return <p className="mt-1 text-[12px] text-muted-foreground">Loading…</p>;
  if (doc.data === "") return <p className="mt-1 text-[12px] text-muted-foreground">Empty</p>;
  const lines = doc.data.replace(/\n$/, "").split("\n");
  const shown = lines.slice(0, shownLines);
  return (
    <>
      <pre className="mt-1.5 max-h-[28rem] overflow-auto rounded border bg-background px-2 py-1.5 font-mono text-[12px] leading-snug select-text">
        {shown.map((line, i) => (
          <div key={i} className={cn("min-h-[1lh] whitespace-pre", diff && LINE_TONE[diffLineKind(line)])}>
            {line}
          </div>
        ))}
      </pre>
      {lines.length > shown.length && (
        <p className="mt-1 text-[12px] text-muted-foreground">
          {lines.length - shown.length} more lines; open Raw for the rest
        </p>
      )}
    </>
  );
}

const LINE_TONE: Record<DiffLineKind, string> = {
  file: "mt-2 font-semibold first:mt-0",
  hunk: "text-blue-600 dark:text-blue-300",
  add: "bg-seafoam-50 text-seafoam-800 dark:bg-seafoam-500/10 dark:text-seafoam-300",
  del: "bg-red-50 text-red-700 dark:bg-red-500/10 dark:text-red-300",
  meta: "text-muted-foreground",
  context: "",
};
