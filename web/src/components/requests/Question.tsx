import { useState } from "react";
import type { Question as QuestionShape, Request } from "~/api/client";
import { InBar } from "~/components/action/bar";
import { useKeys } from "~/lib/keys";
import { Text } from "~/review/Blocks";
import { githubMarkdown } from "~/review/github";
import { takesText } from "./answering";
import { Action, BarActions, CardText, optionClass, Status, type Submit, TextBox, useSend } from "./common";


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

  // The active question is asked in the bar, right above its options; the
  // others wait as cards.
  const asked = (
    <div className="max-h-[40vh] overflow-y-auto">
      <CardText>{q.text}</CardText>
      {q.context && (
        <p className="mt-1.5 text-[13px] whitespace-pre-wrap text-muted-foreground [overflow-wrap:anywhere]">
          <Text text={githubMarkdown(q.context)} />
        </p>
      )}
    </div>
  );
  if (!active) return asked;
  return (
    <InBar>
      <div className="mb-3">{asked}</div>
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
          <div className="flex flex-wrap gap-2">
            {q.options.map((o, i) => (
              <Action
                key={i}
                keyLabel={String(i + 1)}
                label={o}
                primary={i === 0}
                disabled={sending}
                className={optionClass}
                onClick={() => choose(i + 1)}
              />
            ))}
            {takesText(q) && <Action keyLabel="t" label="Write an answer" disabled={sending} onClick={() => setWriting(true)} />}
          </div>
          {request.raised_by === "agent" && <p className="text-[12px] text-muted-foreground">The agent gets the option you pick as your answer.</p>}
        </BarActions>
      )}
      <Status sending={sending} error={error} />
    </InBar>
  );
}
