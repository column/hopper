import { useState } from "react";
import type { DoneCard, Request } from "~/api/client";
import { BarRow, InBar } from "~/components/action/bar";
import { useKeys } from "~/lib/keys";
import { Markdown } from "~/review/Blocks";
import {
  Action,
  BarActions,
  CardText,
  Status,
  type Submit,
  TextBox,
  useSend,
} from "./common";

interface Props {
  request: Request;
  active: boolean;
  submit: Submit;
}

// Done is a chat's agent saying every todo is finished: Ben closes the chat,
// or says what else, which the agent gets as his message.
export function Done({ request, active, submit }: Props) {
  const c = request.payload as DoneCard;
  const [more, setMore] = useState(false);
  const { sending, error, send } = useSend(submit);
  const close = () => !sending && void send({ option: 1 });

  useKeys((e) => {
    if (!active || sending || more) return false;
    if (e.key === "Enter") {
      close();
      return true;
    }
    if (e.key === "r") {
      setMore(true);
      return true;
    }
    return false;
  });

  return (
    <div>
      <CardText>All done. Anything else?</CardText>
      <Markdown text={c.summary} className="mt-1.5 text-[13px]" />
      {active && (
        <InBar>
          {more && !sending ? (
            <TextBox
              label="What else? The agent gets it as your message"
              onCancel={() => setMore(false)}
              onSend={(text) => {
                setMore(false);
                void send({ option: 2, text });
              }}
            />
          ) : (
            <BarActions>
              <BarRow
                button={
                  <Action
                    keyLabel="⏎"
                    label="Close the chat"
                    primary
                    disabled={sending}
                    onClick={close}
                  />
                }
              >
                Stops its agent and removes its worktree
              </BarRow>
              <BarRow
                button={
                  <Action
                    keyLabel="r"
                    label="Anything else"
                    disabled={sending}
                    onClick={() => setMore(true)}
                  />
                }
              >
                Write what else to do; the chat carries on
              </BarRow>
            </BarActions>
          )}
          <Status sending={sending} error={error} />
        </InBar>
      )}
    </div>
  );
}
