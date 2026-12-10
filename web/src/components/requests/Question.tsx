import { useState } from "react";
import type { Question as QuestionShape, Request } from "~/api/client";
import { BarRow, InBar } from "~/components/action/bar";
import { useKeys } from "~/lib/keys";
import { Text } from "~/review/Blocks";
import { githubMarkdown } from "~/review/github";
import { takesText } from "./answering";
import { Action, BarActions, CardText, Status, type Submit, TextBox, useSend } from "./common";

interface Props {
  request: Request;
  active: boolean;
  submit: Submit;
}

export function Question({ request, active, submit }: Props) {
  const q = request.payload as QuestionShape;
  const [writing, setWriting] = useState(false);
  const { sending, error, send } = useSend(submit);
  const choose = (option: number) => !sending && void send({ option });

  useKeys((e) => {
    if (!active || sending || writing) return false;
    const option = Number(e.key);
    if (Number.isInteger(option) && option >= 1 && option <= q.options.length) {
      choose(option);
      return true;
    }
    if (e.key === "t" && takesText(q)) {
      setWriting(true);
      return true;
    }
    return false;
  });

  return (
    <>
      <CardText>{q.text}</CardText>
      {q.context && (
        <p className="mt-1.5 text-[13px] whitespace-pre-wrap text-muted-foreground [overflow-wrap:anywhere]">
          <Text text={githubMarkdown(q.context)} />
        </p>
      )}
      {active && (
        <InBar>
          {writing && !sending ? (
            <TextBox
              label="Your answer for the agent"
              onCancel={() => setWriting(false)}
              onSend={(text) => {
                setWriting(false);
                void send({ text });
              }}
            />
          ) : (
            <BarActions>
              {q.options.map((o, i) => (
                <BarRow key={i} button={<Action keyLabel={String(i + 1)} label={`Answer ${i + 1}`} primary={i === 0} disabled={sending} onClick={() => choose(i + 1)} />}>
                  <span className="text-foreground">{o}</span>, sent to the agent as your answer
                </BarRow>
              ))}
              {takesText(q) && (
                <BarRow button={<Action keyLabel="t" label="Write an answer" disabled={sending} onClick={() => setWriting(true)} />}>
                  Answer in your own words instead
                </BarRow>
              )}
            </BarActions>
          )}
          <Status sending={sending} error={error} />
        </InBar>
      )}
    </>
  );
}
