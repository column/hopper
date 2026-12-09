import { useState } from "react";
import type { Request, Review as ReviewShape } from "../api";
import { useKeys } from "../keys";
import { Status, type Submit, TextBox, useSend } from "./common";

interface Props {
  request: Request;
  active: boolean;
  submit: Submit;
}

export function Review({ request, active, submit }: Props) {
  const r = request.payload as ReviewShape;
  const [redirecting, setRedirecting] = useState(false);
  const { sending, error, send } = useSend(submit);

  useKeys((e) => {
    if (!active || sending || redirecting) return false;
    if (e.key === "a") {
      void send({ option: 1 });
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
      <p className="card-text">{r.summary}</p>
      {r.next && (
        <p className="card-context">
          <span className="label">Next</span> {r.next}
        </p>
      )}
      {redirecting && !sending ? (
        <TextBox
          label="What to do instead"
          onCancel={() => setRedirecting(false)}
          onSend={(text) => {
            setRedirecting(false);
            void send({ text });
          }}
        />
      ) : (
        active && <p className="hint">a approve · r redirect</p>
      )}
      <Status sending={sending} error={error} />
    </>
  );
}
