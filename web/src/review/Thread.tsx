import { useState } from "react";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "@/lib/utils";
import type { Comment, Thread as ThreadShape } from "~/api/client";
import type { CommentChange } from "~/api/queries";
import { ErrorText } from "~/components/requests/common";

// The daemon's limit on one comment.
export const commentLimit = 2000;

export type Change = (c: CommentChange) => Promise<unknown>;

const stateLabel: Record<ThreadShape["state"], string> = {
  draft: "Draft, not sent",
  sending: "Sending to the agent",
  sent: "Waiting for the coder",
  answered: "Answered",
  resolved: "Resolved",
};

interface EditorProps {
  label: string;
  initial?: string;
  saveLabel?: string;
  onSave: (body: string) => Promise<unknown>;
  onCancel: () => void;
  // text and onText keep the text outside, for a box that moves as Ben
  // changes what it is about.
  text?: string;
  onText?: (text: string) => void;
}

// Editor is a comment box: Enter saves, Shift+Enter starts a new line, Escape
// cancels.
export function Editor({ label, initial = "", saveLabel = "Save draft", onSave, onCancel, ...outside }: EditorProps) {
  const [own, setOwn] = useState(initial);
  const text = outside.text ?? own;
  const setText = outside.onText ?? setOwn;
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const save = async () => {
    if (text.trim() === "" || saving) return;
    setSaving(true);
    setError("");
    try {
      await onSave(text.trim());
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setSaving(false);
    }
  };
  return (
    <div className="font-sans">
      <Textarea
        aria-label={label}
        placeholder={label}
        autoFocus
        rows={3}
        maxLength={commentLimit}
        value={text}
        className="bg-background text-[13px]"
        onChange={(e) => setText(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Escape") {
            e.preventDefault();
            onCancel();
          } else if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
            e.preventDefault();
            void save();
          }
        }}
      />
      <div className="mt-1.5 flex items-center gap-2">
        <Button type="button" size="sm" variant="primary" disabled={saving || text.trim() === ""} onClick={() => void save()}>
          {saveLabel}
        </Button>
        <Button type="button" size="sm" variant="secondary" onClick={onCancel}>
          Cancel
        </Button>
        <span className="text-[12px] text-muted-foreground">Drafts go to the agent when you send comments from the review card</span>
      </div>
      {error && <ErrorText className="mt-1">{error}</ErrorText>}
    </div>
  );
}

function Small({ onClick, children, disabled }: { onClick: () => void; children: React.ReactNode; disabled?: boolean }) {
  return (
    <button type="button" disabled={disabled} onClick={onClick} className="text-[12px] text-blue-600 hover:underline disabled:opacity-50 dark:text-blue-300">
      {children}
    </button>
  );
}

function CommentView({ c, change }: { c: Comment; change: Change }) {
  const [editing, setEditing] = useState(false);
  const [error, setError] = useState("");
  const draft = c.state === "draft";
  if (editing) {
    return (
      <Editor
        label="Edit your draft"
        initial={c.body}
        onSave={async (body) => {
          await change({ op: "edit", id: c.id, body });
          setEditing(false);
        }}
        onCancel={() => setEditing(false)}
      />
    );
  }
  const remove = async () => {
    setError("");
    try {
      await change({ op: "delete", id: c.id });
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };
  return (
    <div className={cn("text-[13px]", draft && "rounded border border-dashed border-yellow-500/70 px-2 py-1.5")}>
      <p className="mb-0.5 flex items-baseline gap-2 text-[12px] text-muted-foreground">
        <span className="font-medium text-foreground">{c.author === "ben" ? "You" : "Coder"}</span>
        {draft && <span className="text-yellow-700 dark:text-yellow-500">draft</span>}
        {draft && (
          <span className="ml-auto flex gap-3">
            <Small onClick={() => setEditing(true)}>Edit</Small>
            <Small onClick={() => void remove()}>Delete</Small>
          </span>
        )}
      </p>
      <p className="whitespace-pre-wrap [overflow-wrap:anywhere]">{c.body}</p>
      {error && <ErrorText className="mt-1">{error}</ErrorText>}
    </div>
  );
}

interface ThreadProps {
  thread: ThreadShape;
  change: Change;
  quote?: boolean;
  place?: string;
}

// Thread is one of Ben's threads where it sits on a doc: his comment, the
// coder's replies, and what he can do next.
export function Thread({ thread, change, quote, place }: ThreadProps) {
  const [replying, setReplying] = useState(false);
  const [error, setError] = useState("");
  const open = thread.state === "sent" || thread.state === "answered";
  const pendingReply = thread.comments.some((c) => c.state === "draft" && c.id !== thread.id);
  const resolve = async () => {
    setError("");
    try {
      await change({ op: "resolve", id: thread.id });
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };
  return (
    <div
      data-thread={thread.id}
      className={cn("my-1.5 grid gap-2 rounded-md border bg-background px-3 py-2 font-sans shadow-xs", thread.state === "resolved" && "opacity-70")}
    >
      <p className="flex items-baseline gap-2 text-[12px] text-muted-foreground">
        <span>{stateLabel[thread.state]}</span>
        {open && (
          <span className="ml-auto flex gap-3">
            {!replying && !pendingReply && <Small onClick={() => setReplying(true)}>Reply</Small>}
            <Small onClick={() => void resolve()}>Resolve</Small>
          </span>
        )}
      </p>
      {place && <p className="-mt-1.5 text-[12px] text-muted-foreground [overflow-wrap:anywhere]">{place}</p>}
      {quote && thread.quote && (
        <pre className="max-h-40 overflow-auto rounded border bg-gray-25 px-2 py-1 font-mono text-[12px] leading-snug whitespace-pre dark:bg-white/[0.03]">{thread.quote}</pre>
      )}
      {thread.comments.map((c) => (
        <CommentView key={c.id} c={c} change={change} />
      ))}
      {replying && (
        <Editor
          label="Reply in this thread"
          onSave={async (body) => {
            await change({ op: "draft", d: { thread_id: thread.id, body } });
            setReplying(false);
          }}
          onCancel={() => setReplying(false)}
        />
      )}
      {error && <ErrorText className="mt-0">{error}</ErrorText>}
    </div>
  );
}
