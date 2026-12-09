import { useState } from "react";
import type { Answer } from "../api";

export const answerTextLimit = 1000;

export type Submit = (a: Answer) => Promise<void>;

export function useSend(submit: Submit) {
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");
  const send = async (a: Answer) => {
    setSending(true);
    setError("");
    try {
      await submit(a);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setSending(false);
    }
  };
  return { sending, error, send };
}

interface TextBoxProps {
  label: string;
  limit?: number;
  onSend: (text: string) => void;
  onCancel: () => void;
}

export function TextBox({ label, limit = answerTextLimit, onSend, onCancel }: TextBoxProps) {
  const [text, setText] = useState("");
  return (
    <div className="textbox">
      <textarea
        aria-label={label}
        autoFocus
        rows={3}
        maxLength={limit}
        value={text}
        onChange={(e) => setText(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Escape") {
            e.preventDefault();
            onCancel();
          } else if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
            e.preventDefault();
            if (text.trim() !== "") onSend(text.trim());
          }
        }}
      />
      <p className="hint">enter send · shift+enter new line · esc cancel</p>
    </div>
  );
}

export function Status({ sending, error }: { sending: boolean; error: string }) {
  if (sending) return <p className="sending">Sending…</p>;
  if (error) return <p className="error">{error}</p>;
  return null;
}
