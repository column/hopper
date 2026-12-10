import { useState } from "react";
import type { Request, Review as ReviewShape } from "~/api/client";
import { BarRow, InBar } from "~/components/action/bar";
import { useKeys } from "~/lib/keys";
import { Action, BarActions, CardText, Status, type Submit, TextBox, useSend } from "./common";

interface Props {
  request: Request;
  active: boolean;
  submit: Submit;
}

export function Review({ request, active, submit }: Props) {
  const r = request.payload as ReviewShape;
  const [redirecting, setRedirecting] = useState(false);
  const { sending, error, send } = useSend(submit);
  const approve = () => void send({ option: 1 });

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
    <>
      <CardText>{r.summary}</CardText>
      {active && (
        <InBar>
          {redirecting && !sending ? (
            <TextBox
              label="Your note for the agent: what to do instead"
              onCancel={() => setRedirecting(false)}
              onSend={(text) => {
                setRedirecting(false);
                void send({ text });
              }}
            />
          ) : (
            <BarActions>
              <BarRow button={<Action keyLabel="a" label="Approve" primary disabled={sending} onClick={approve} />}>
                {r.next ? <>The agent goes ahead with: <span className="text-foreground">{r.next}</span></> : "The agent carries on with its todo list"}
              </BarRow>
              <BarRow button={<Action keyLabel="r" label="Redirect" disabled={sending} onClick={() => setRedirecting(true)} />}>
                Write a note; it goes back to the agent instead
              </BarRow>
            </BarActions>
          )}
          <Status sending={sending} error={error} />
        </InBar>
      )}
    </>
  );
}
