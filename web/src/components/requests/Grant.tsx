import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { Input } from "@/components/ui/input";
import { cn } from "@/lib/utils";
import { approveGrant, denyGrant, type GrantRequest, type Request } from "~/api/client";
import { keys, useGrants } from "~/api/queries";
import { useKeys } from "~/lib/keys";
import { BarRow, InBar } from "~/components/action/bar";
import { Action, BarActions, CardText, ErrorText, Fields, Status, TextBox } from "./common";
import { asDuration, lengths, spoken } from "./granting";

// A denial's reason is at most this long.
const denyReasonLimit = 300;
// The run cap when the agent named none.
const defaultRuns = 50;

interface Props {
  request: Request;
  active: boolean;
  onDecided?: () => void;
}

// Grant is an agent asking for runs inside a scope to run without a card.
// Ben may approve it as asked, shorter or with fewer runs, or deny it.
export function Grant({ request, active, onDecided }: Props) {
  const client = useQueryClient();
  const grants = useGrants();
  const asked = grants.data?.requests.find((g) => g.id === request.id);
  const [length, setLength] = useState(0);
  const [runs, setRuns] = useState("");
  const [denying, setDenying] = useState(false);
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");

  const askedLength = asked?.minutes ?? 0;
  const askedRuns = asked?.asked.max_runs || defaultRuns;
  const chosenLength = length || askedLength;
  const chosenRuns = runs === "" ? askedRuns : Number(runs);
  const badRuns = !Number.isInteger(chosenRuns) || chosenRuns < 1 || chosenRuns > askedRuns;

  const decide = async (call: () => Promise<unknown>) => {
    setSending(true);
    setError("");
    try {
      await call();
      void client.invalidateQueries({ queryKey: keys.runGrants });
      onDecided?.();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      void client.invalidateQueries({ queryKey: keys.runGrants });
    } finally {
      setSending(false);
    }
  };

  const waiting = !!asked && !sending && !denying;
  const approve = () => {
    if (!asked || asked.problem || badRuns || chosenLength < 1) return;
    void decide(() => approveGrant(asked.id, asked.digest ?? "", asDuration(chosenLength), chosenRuns));
  };

  useKeys((e) => {
    if (!active || !waiting) return false;
    if (e.key === "d") {
      setDenying(true);
      return true;
    }
    if (e.key === "a") {
      approve();
      return true;
    }
    return false;
  }, true);

  if (!asked) {
    if (grants.error) return <ErrorText className="mt-0">{grants.error.message}</ErrorText>;
    return grants.data ? <CardText>{request.title}: decided</CardText> : null;
  }

  return (
    <div>
      <p className="text-[14px] leading-5 whitespace-pre-wrap [overflow-wrap:anywhere]">{asked.asked.reason}</p>
      <p className="mt-3 rounded-md border bg-gray-25 px-2.5 py-2 text-[13px] [overflow-wrap:anywhere] dark:bg-white/[0.02]">{asked.words}</p>
      <Fields
        rows={[
          [
            "For",
            <span className="flex flex-wrap gap-1.5">
              {lengths(askedLength).map((m) => (
                <button
                  key={m}
                  type="button"
                  disabled={!waiting}
                  aria-pressed={m === chosenLength}
                  onClick={() => setLength(m)}
                  className={cn(
                    "cursor-pointer rounded border px-1.5 text-[12px]",
                    m === chosenLength ? "border-blue-500 bg-blue-500 text-white" : "hover:border-gray-300 dark:hover:border-white/20",
                  )}
                >
                  {spoken(m)}
                  {m === askedLength && " (asked)"}
                </button>
              ))}
            </span>,
          ],
          [
            "Runs",
            <span className="flex items-center gap-2">
              <Input
                type="number"
                aria-label="Run cap"
                min={1}
                max={askedRuns}
                value={runs === "" ? String(askedRuns) : runs}
                disabled={!waiting}
                onChange={(e) => setRuns(e.target.value)}
                className="h-6 w-20 text-[12px]"
              />
              <span className="text-[12px] text-muted-foreground">at most {askedRuns}, as asked</span>
            </span>,
          ],
        ]}
      />
      {active && (
        <InBar>
          {denying && !sending ? (
            <TextBox
              label="Why not? Your reason goes to the agent"
              limit={denyReasonLimit}
              onCancel={() => setDenying(false)}
              onSend={(text) => {
                setDenying(false);
                void decide(() => denyGrant(asked.id, text));
              }}
            />
          ) : (
            waiting && <GrantActions asked={asked} length={chosenLength} runs={chosenRuns} badRuns={badRuns} onApprove={approve} onDeny={() => setDenying(true)} />
          )}
          <Status sending={sending} error={error} />
        </InBar>
      )}
    </div>
  );
}

interface ActionsProps {
  asked: GrantRequest;
  length: number;
  runs: number;
  badRuns: boolean;
  onApprove: () => void;
  onDeny: () => void;
}

// GrantActions says what approving does: for how long, and how many runs.
function GrantActions({ asked, length, runs, badRuns, onApprove, onDeny }: ActionsProps) {
  return (
    <BarActions>
      {asked.problem && <ErrorText className="mt-0">Can't approve: {asked.problem}</ErrorText>}
      {!asked.problem && badRuns && <ErrorText className="mt-0">The run cap is a whole number from 1 to what was asked</ErrorText>}
      {!asked.problem && (
        <BarRow button={<Action keyLabel="a" label="Approve" primary disabled={badRuns || length < 1} onClick={onApprove} />}>
          Runs inside this scope run without asking for {spoken(length)}, up to {runs} {runs === 1 ? "run" : "runs"}. Revoke it any time from
          the strip at the top.
        </BarRow>
      )}
      <BarRow button={<Action keyLabel="d" label="Deny" onClick={onDeny} />}>Grant nothing; write why, and the agent gets your reason</BarRow>
    </BarActions>
  );
}
