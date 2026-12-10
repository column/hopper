import type { ErrorShape, Request } from "~/api/client";
import { BarRow, InBar } from "~/components/action/bar";
import { useKeys } from "~/lib/keys";
import { Action, BarActions, CardText, Status, type Submit, useSend } from "./common";

interface Props {
  request: Request;
  active: boolean;
  submit: Submit;
}

const roleNoun = { main: "coder", review: "reviewer" } as const;

// ErrorCard is the daemon giving up on restarting a role's session: Retry
// starts it again, Abandon leaves it stopped.
export function ErrorCard({ request, active, submit }: Props) {
  const e = request.payload as ErrorShape;
  const who = roleNoun[e.role] ?? "agent";
  const { sending, error, send } = useSend(submit);
  const retry = () => void send({ option: 1 });
  const abandon = () => void send({ option: 2 });

  useKeys((k) => {
    if (!active || sending) return false;
    if (k.key === "r") retry();
    else if (k.key === "x") abandon();
    else return false;
    return true;
  });

  return (
    <>
      <CardText>{e.what}</CardText>
      {e.tried && <p className="mt-2 text-[13px] text-muted-foreground [overflow-wrap:anywhere]">Tried: {e.tried}</p>}
      {active && (
        <InBar>
          <BarActions>
            <BarRow button={<Action keyLabel="r" label="Retry" primary disabled={sending} onClick={retry} />}>
              Clear the failures and start the {who} again
            </BarRow>
            <BarRow button={<Action keyLabel="x" label="Abandon" disabled={sending} onClick={abandon} />}>
              Leave the {who} stopped until you restart the task
            </BarRow>
          </BarActions>
          <Status sending={sending} error={error} />
        </InBar>
      )}
    </>
  );
}
