import { useState } from "react";
import { Kbd } from "@/components/ui/kbd";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "@/lib/utils";
import type { CloseCard, LandedCommit, MergeCard, PRLink, PRView, Request, ReviewersCard } from "~/api/client";
import { BarRow, InBar } from "~/components/action/bar";
import { useClaim, useKeys } from "~/lib/keys";
import { Markdown } from "~/review/Blocks";
import { Action, Actions, BarActions, CardText, ErrorText, Fields, Status, type Submit, TextBox, useSend } from "./common";
import { cardNoteLimit, ciText, closeCommentLimit, liveCI, closeDoes, commentCleared, keepOpenLimit, maxPicks, parseLogins, requestDoes, shortSHA, toggle, whyText } from "./pulls";

interface Props {
  request: Request;
  active: boolean;
  submit: Submit;
}

interface PRProps extends Props {
  // pr is the task's PR as GitHub was last read, for its live CI.
  pr?: PRView;
}

function Overview({ children }: { children: React.ReactNode }) {
  return <p className="mb-1 text-meta text-muted-foreground">{children}</p>;
}

function PRTitle({ pr }: { pr: PRLink }) {
  return (
    <CardText>
      <a className="hover:underline" href={pr.url} target="_blank" rel="noreferrer">
        {pr.title || `PR #${pr.number}`}
      </a>
    </CardText>
  );
}

function ItemBox({ title, children }: { title: React.ReactNode; children: React.ReactNode }) {
  return (
    <div className="mt-3 rounded-md border bg-gray-25 px-2.5 py-2 text-note dark:bg-white/[0.02]">
      <p className="font-medium">{title}</p>
      {children}
    </div>
  );
}

function emptyPeople(peopleOnly?: boolean): string {
  return peopleOnly ? "No review team or code owners to suggest: add someone with t" : "No suggestions: add someone with t";
}

// Reviewers is a pick list: who to ask for a review on the PR.
export function Reviewers({ request, active, submit, pr }: PRProps) {
  const c = request.payload as ReviewersCard;
  // hopper can refresh an open card's list, as when the review team changes,
  // so only the people Ben added by hand are kept here, below it.
  const [added, setAdded] = useState<string[]>([]);
  const suggested = c.suggested ?? [];
  const people = [...suggested, ...added.filter((who) => !suggested.includes(who))];
  const [picks, setPicks] = useState<string[]>([]);
  const [adding, setAdding] = useState(false);
  const [noting, setNoting] = useState(false);
  const [addError, setAddError] = useState("");
  const { sending, error, send } = useSend(submit);

  const request_ = () => picks.length > 0 && !sending && void send({ option: 1, picks });
  const nobody = () => !sending && setNoting(true);
  const pick = (who: string) => setPicks((p) => (p.includes(who) || p.length < maxPicks ? toggle(p, who) : p));

  useClaim(["n", "t"], active);
  useKeys((e) => {
    if (!active || sending || adding || noting) return false;
    // j and k move through the queue, so a number toggles that person.
    const n = Number(e.key);
    if (Number.isInteger(n) && n >= 1 && n <= Math.min(people.length, 9)) {
      pick(people[n - 1]);
      return true;
    }
    if (e.key === "Enter") {
      request_();
      return true;
    }
    if (e.key === "n") {
      nobody();
      return true;
    }
    if (e.key === "t") {
      setAdding(true);
      return true;
    }
    return false;
  });

  const add = (text: string) => {
    const { logins, bad } = parseLogins(text);
    if (bad.length > 0) {
      setAddError(`Not a GitHub login or org/team: ${bad.join(", ")}`);
      return;
    }
    setAddError("");
    setAdding(false);
    setAdded((a) => [...a, ...logins.filter((l) => !a.includes(l))]);
    setPicks((p) => [...p, ...logins.filter((l) => !p.includes(l))].slice(0, maxPicks));
  };

  return (
    <div>
      <Overview>
        PR #{c.pr.number} · {ciText(liveCI(c.ci, c.pr.number, pr))} · {whyText(c.why)}
      </Overview>
      <PRTitle pr={c.pr} />
      <ItemBox title={people.length > 0 ? "Who to ask" : emptyPeople(c.people)}>
        <ul className="mt-1.5 grid gap-0.5">
          {people.map((who, i) => (
            <li key={who}>
              <button
                type="button"
                className={cn(
                  "flex w-full cursor-pointer items-center gap-2 rounded px-1.5 py-1 text-left font-mono text-meta hover:bg-gray-100 dark:hover:bg-white/10",
                  picks.includes(who) && "bg-gray-100 dark:bg-white/10",
                )}
                onClick={() => pick(who)}
              >
                {i < 9 && <Kbd>{i + 1}</Kbd>}
                <span className={cn("w-4 text-center", picks.includes(who) ? "text-foreground" : "text-muted-foreground")}>
                  {picks.includes(who) ? "✓" : "·"}
                </span>
                {who}
                {who === "column-reviewbot" && <span className="font-sans text-muted-foreground">the review bot</span>}
              </button>
            </li>
          ))}
        </ul>
      </ItemBox>
      {active && (
        <InBar>
          {noting && !sending ? (
            <TextBox
              label="Nobody for now. A note for the coder, if any"
              limit={cardNoteLimit}
              optional
              onCancel={() => setNoting(false)}
              onSend={(text) => {
                setNoting(false);
                void send(text ? { option: 2, text } : { option: 2 });
              }}
            />
          ) : adding && !sending ? (
            <>
              <TextBox label="GitHub logins or org/team, separated by commas" limit={400} onCancel={() => setAdding(false)} onSend={add} />
              {addError && <ErrorText>{addError}</ErrorText>}
            </>
          ) : (
            <BarActions>
              <BarRow
                button={
                  <Action
                    keyLabel="⏎"
                    label={picks.length > 0 ? `Request ${picks.length}` : "Request"}
                    primary
                    disabled={sending || picks.length === 0}
                    onClick={request_}
                  />
                }
              >
                {requestDoes(picks, c.pr.number)}
              </BarRow>
              <BarRow button={<Action keyLabel="t" label="Add someone" disabled={sending} onClick={() => setAdding(true)} />}>
                Type a login that isn't listed; it is added and picked
              </BarRow>
              <BarRow button={<Action keyLabel="n" label="Nobody for now" disabled={sending} onClick={nobody} />}>
                Ask nobody, with a note for the coder if you like; the card comes back if GitHub still needs a review
              </BarRow>
            </BarActions>
          )}
          <Status sending={sending} error={error} />
        </InBar>
      )}
    </div>
  );
}

// Merge asks Ben to merge the PR; the daemon squash-merges it.
export function Merge({ request, active, submit, pr }: PRProps) {
  const c = request.payload as MergeCard;
  const [noting, setNoting] = useState(false);
  const { sending, error, send } = useSend(submit);
  const merge = () => !sending && void send({ option: 1 });
  const notYet = () => !sending && setNoting(true);

  useClaim(["n"], active);
  useKeys((e) => {
    if (!active || sending || noting) return false;
    if (e.key === "Enter") {
      merge();
      return true;
    }
    if (e.key === "n") {
      notYet();
      return true;
    }
    return false;
  });

  const rows: [string, React.ReactNode][] = [
    ["CI", ciText(liveCI(c.ci, c.pr.number, pr)).replace(/^CI /, "")],
    ["Approved", c.approvals?.length ? c.approvals.join(", ") : "nobody"],
    ["Head", <span className="font-mono">{shortSHA(c.head)}</span>],
  ];
  return (
    <div>
      <Overview>
        PR #{c.pr.number} · ready to merge
      </Overview>
      <PRTitle pr={c.pr} />
      {c.summary && <Markdown text={c.summary} className="mt-1.5 text-note text-muted-foreground" />}
      <Fields rows={rows} />
      {active && (
        <InBar>
          {noting && !sending ? (
            <TextBox
              label="Not yet. A note for the coder, if any"
              limit={cardNoteLimit}
              optional
              onCancel={() => setNoting(false)}
              onSend={(text) => {
                setNoting(false);
                void send(text ? { option: 2, text } : { option: 2 });
              }}
            />
          ) : (
            <BarActions>
              <BarRow button={<Action keyLabel="⏎" label="Merge" primary disabled={sending} onClick={merge} />}>
                Squash-merge PR #{c.pr.number} at {shortSHA(c.head)}; the branch stays until you close the task
              </BarRow>
              <BarRow button={<Action keyLabel="n" label="Not yet" disabled={sending} onClick={notYet} />}>
                Leave it open, with a note for the coder if you like; a new commit on the PR brings the card back
              </BarRow>
            </BarActions>
          )}
          <Status sending={sending} error={error} />
        </InBar>
      )}
    </div>
  );
}

function LandedTitle({ landed }: { landed: LandedCommit }) {
  if (!landed.url) return <CardText>Commit {landed.sha}</CardText>;
  return (
    <CardText>
      <a className="hover:underline" href={landed.url} target="_blank" rel="noreferrer">
        Commit {shortSHA(landed.sha)} on main
      </a>
    </CardText>
  );
}

function closedBy(c: CloseCard): string {
  if (c.landed) return `Landed ${shortSHA(c.landed.sha)} on main${c.landed.deployed ? " and deployed" : ""}`;
  return `PR #${c.pr?.number} merged`;
}

// Close ends the task once its PR is merged, or its work landed on main, with
// a Linear comment Ben can edit.
export function Close({ request, active, submit }: Props) {
  const c = request.payload as CloseCard;
  const [comment, setComment] = useState(c.comment ?? "");
  const [editing, setEditing] = useState(false);
  const [keeping, setKeeping] = useState(false);
  const { sending, error, send } = useSend(submit);
  const cleared = commentCleared(c.comment, comment);
  const close = () => !sending && !cleared && void send({ option: 1, text: comment.trim() });

  useKeys((e) => {
    if (!active || sending || keeping || editing) return false;
    if (e.key === "Enter") {
      close();
      return true;
    }
    if (e.key === "e" && c.ticket) {
      setEditing(true);
      return true;
    }
    if (e.key === "o") {
      setKeeping(true);
      return true;
    }
    return false;
  });

  return (
    <div>
      <Overview>
        {closedBy(c)}
        {c.ticket && <> · {c.ticket}</>}
      </Overview>
      {c.landed ? <LandedTitle landed={c.landed} /> : c.pr && <PRTitle pr={c.pr} />}
      {c.ticket && (
        <ItemBox title={`Comment for ${c.ticket}`}>
          {editing ? (
            <>
              <Textarea
                aria-label={`Comment for ${c.ticket}`}
                className="mt-1.5 font-mono text-meta"
                autoFocus
                rows={8}
                maxLength={closeCommentLimit}
                value={comment}
                onChange={(e) => setComment(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Escape") {
                    e.preventDefault();
                    setEditing(false);
                  }
                }}
              />
              <Actions className="mt-2">
                <Action keyLabel="esc" label="Done editing" onClick={() => setEditing(false)} />
              </Actions>
            </>
          ) : (
            <Markdown text={comment} className="mt-1.5 text-note" />
          )}
        </ItemBox>
      )}
      {active && (
        <InBar>
          {keeping && !sending ? (
            <TextBox
              label="Why keep it open? It goes to the coder; nothing is posted"
              limit={keepOpenLimit}
              onCancel={() => setKeeping(false)}
              onSend={(text) => {
                setKeeping(false);
                void send({ option: 2, text });
              }}
            />
          ) : (
            <BarActions>
              <BarRow button={<Action keyLabel="⏎" label="Close the task" primary disabled={sending || editing || cleared} onClick={close} />}>
                {cleared ? `The comment is empty; write one for ${c.ticket} first` : closeDoes(c.ticket, c.close_state, comment)}
              </BarRow>
              {c.ticket && (
                <BarRow button={<Action keyLabel="e" label="Edit comment" disabled={sending || editing} onClick={() => setEditing(true)} />}>
                  Change what is posted on {c.ticket} before you close
                </BarRow>
              )}
              <BarRow button={<Action keyLabel="o" label="Keep open" disabled={sending || editing} onClick={() => setKeeping(true)} />}>
                Write why for the coder; the task stays as it is
              </BarRow>
            </BarActions>
          )}
          <Status sending={sending} error={error} />
        </InBar>
      )}
    </div>
  );
}
