import { useState } from "react";
import { Button } from "@/components/ui/button";
import { Kbd } from "@/components/ui/kbd";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "@/lib/utils";
import type { Answer } from "~/api/client";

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
  // optional lets Send go with nothing typed.
  optional?: boolean;
  onSend: (text: string) => void;
  onCancel: () => void;
}

export function TextBox({ label, limit = answerTextLimit, optional, onSend, onCancel }: TextBoxProps) {
  const [text, setText] = useState("");
  const send = () => (optional || text.trim() !== "") && onSend(text.trim());
  return (
    <div>
      <Textarea
        aria-label={label}
        placeholder={label}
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
            send();
          }
        }}
      />
      <Actions className="mt-2">
        <Action keyLabel="⏎" label="Send" primary onClick={send} />
        <Action keyLabel="esc" label="Cancel" onClick={onCancel} />
      </Actions>
    </div>
  );
}

export function Actions({ className, children }: { className?: string; children: React.ReactNode }) {
  return <div className={cn("mt-4 flex flex-wrap items-center gap-2", className)}>{children}</div>;
}

// BarActions stacks a card's actions in the bar, one per line.
export function BarActions({ children }: { children: React.ReactNode }) {
  return <div className="grid gap-2">{children}</div>;
}

interface ActionProps {
  keyLabel?: string;
  label: React.ReactNode;
  primary?: boolean;
  disabled?: boolean;
  className?: string;
  onClick: () => void;
  onPointerEnter?: () => void;
  onFocus?: () => void;
}

// Action is a button that shows the key that does the same.
export function Action({ keyLabel, label, primary, disabled, className, onClick, onPointerEnter, onFocus }: ActionProps) {
  return (
    <Button
      type="button"
      size="sm"
      variant={primary ? "primary" : "secondary"}
      disabled={disabled}
      className={className}
      onClick={onClick}
      onPointerEnter={onPointerEnter}
      onFocus={onFocus}
    >
      {label}
      {keyLabel && <Kbd className={cn(primary && "bg-white/20 text-white")}>{keyLabel}</Kbd>}
    </Button>
  );
}

export function Status({ sending, error }: { sending: boolean; error: string }) {
  if (sending) return <p className="mt-2 text-note text-muted-foreground">Sending…</p>;
  if (error) return <ErrorText>{error}</ErrorText>;
  return null;
}

export function ErrorText({ className, children }: { className?: string; children: React.ReactNode }) {
  return <p className={cn("mt-2 text-note whitespace-pre-wrap text-red-600 dark:text-red-400", className)}>{children}</p>;
}

export function CardText({ children }: { children: React.ReactNode }) {
  return <p className="text-body font-medium whitespace-pre-wrap [overflow-wrap:anywhere]">{children}</p>;
}

// Fields lays out labelled lines: the label muted on the left, the value beside it.
export function Fields({ className, rows }: { className?: string; rows: [string, React.ReactNode][] }) {
  return (
    <dl className={cn("mt-3 text-note leading-5", className)}>
      {rows.map(([name, value], i) => (
        <div key={i} className="grid grid-cols-[72px_minmax(0,1fr)] gap-3 py-0.5">
          <dt className="text-muted-foreground">{name}</dt>
          <dd className="whitespace-pre-wrap [overflow-wrap:anywhere]">{value}</dd>
        </div>
      ))}
    </dl>
  );
}

// optionClass lets a long option wrap inside its button rather than run off
// the bar.
export const optionClass = "h-auto min-h-8 max-w-full py-1.5 text-left whitespace-normal [overflow-wrap:anywhere]";
