import type { ProblemCard, Request } from "~/api/client";
import { BarRow, InBar } from "~/components/action/bar";
import { useKeys } from "~/lib/keys";
import { Action, BarActions, CardText, Fields, Status, type Submit, useSend } from "./common";

// ProblemNotice is the daemon saying what it cannot do without Ben and what
// would fix it. It closes itself once the problem is gone; Enter dismisses
// it until then.
export function ProblemNotice({ request, active, submit }: { request: Request; active: boolean; submit: Submit }) {
  const e = request.payload as ProblemCard;
  const { sending, error, send } = useSend(submit);
  const dismiss = () => !sending && void send({ option: 1 });

  useKeys((k) => {
    if (!active || sending || k.key !== "Enter") return false;
    dismiss();
    return true;
  });

  const rows: [string, React.ReactNode][] = [];
  if (e.fix) rows.push(["Fix", e.fix]);
  if (e.detail) rows.push(["Said", <code className="font-mono text-[12px]">{e.detail}</code>]);
  return (
    <div>
      <CardText>{e.problem}</CardText>
      {rows.length > 0 && <Fields rows={rows} />}
      {active && (
        <InBar>
          <BarActions>
            <BarRow button={<Action keyLabel="⏎" label="Dismiss" disabled={sending} onClick={dismiss} />}>
              Hide it until the problem goes away and comes back
            </BarRow>
          </BarActions>
          <Status sending={sending} error={error} />
        </InBar>
      )}
    </div>
  );
}
