import { useState } from "react";
import type { Question as QuestionShape, Request } from "../api";
import { useKeys } from "../keys";
import { Status, type Submit, TextBox, useSend } from "./common";
import { questionHint, takesText } from "./answering";

interface Props {
  request: Request;
  active: boolean;
  submit: Submit;
}

export function Question({ request, active, submit }: Props) {
  const q = request.payload as QuestionShape;
  const [writing, setWriting] = useState(false);
  const { sending, error, send } = useSend(submit);

  useKeys((e) => {
    if (!active || sending || writing) return false;
    const option = Number(e.key);
    if (Number.isInteger(option) && option >= 1 && option <= q.options.length) {
      void send({ option });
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
      <p className="card-text">{q.text}</p>
      {q.context && <p className="card-context">{q.context}</p>}
      <ol className="options">
        {q.options.map((o, i) => (
          <li key={i} onClick={() => active && !sending && void send({ option: i + 1 })}>
            <kbd>{i + 1}</kbd>
            <span>{o}</span>
          </li>
        ))}
      </ol>
      {writing && !sending && takesText(q) ? (
        <TextBox
          label="Answer in your own words"
          onCancel={() => setWriting(false)}
          onSend={(text) => {
            setWriting(false);
            void send({ text });
          }}
        />
      ) : (
        active && <p className="hint">{questionHint(q)}</p>
      )}
      <Status sending={sending} error={error} />
    </>
  );
}
