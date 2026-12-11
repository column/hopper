import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";
import { createQuickTask, type Row } from "~/api/client";
import { keys, useParents, useRepos } from "~/api/queries";
import { Action, Actions, ErrorText } from "~/components/requests/common";
import { Field, ParentSelect, submitKeys } from "./fields";
import { fileBlocked, firstParent, textLimit, titleLimit, tracked } from "./parents";

interface Props {
  // The task selected when Ben opened the form; its parent is the default.
  selected: Row | null;
  onFiled: (row: Row) => void;
  onCancel: () => void;
}

// QuickTaskForm files a ticket in Todo under a tracked parent and queues its
// task, in one call.
export function QuickTaskForm({ selected, onFiled, onCancel }: Props) {
  const client = useQueryClient();
  const parentsQuery = useParents();
  const parents = tracked(parentsQuery.data ?? []);
  const repos = useRepos().data ?? [];
  const [title, setTitle] = useState("");
  const [text, setText] = useState("");
  const [parentId, setParentId] = useState("");
  const [repo, setRepo] = useState("");
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");
  const [tried, setTried] = useState(false);
  const parent = parentId || firstParent(parents, selected);
  const blocked = parentsQuery.isPending ? "" : fileBlocked(title, parent, repo, parentsQuery.error?.message);
  const ready = !parentsQuery.isPending && blocked === "" && !sending;
  // why shows once Ben has a title or tried to file; an empty form needs no telling.
  const why = blocked && (tried || title.trim() !== "") ? blocked : "";

  const submit = async () => {
    setTried(true);
    if (!ready) return;
    setSending(true);
    setError("");
    try {
      const row = await createQuickTask({ title: title.trim(), text: text.trim(), parent, repo });
      await client.invalidateQueries({ queryKey: keys.view });
      onFiled(row);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      setSending(false);
    }
  };

  return (
    <div className="no-scrollbar h-full overflow-y-auto px-6 pt-5 pb-8">
      <h2 className="text-[20px] leading-[1.2] font-medium tracking-[-0.022em] text-blue-800 dark:text-white">New task</h2>
      <p className="mt-1.5 text-[13px] text-muted-foreground">Files the issue in Todo under the parent, and queues its task to start.</p>
      <div className="mt-5 grid max-w-xl gap-4">
        <Field label="Title">
          <Input inputSize="sm" autoFocus maxLength={titleLimit} value={title} onChange={(e) => setTitle(e.target.value)} onKeyDown={submitKeys(submit, onCancel)} />
        </Field>
        <Field label="Details for the ticket (optional)">
          <Textarea rows={5} maxLength={textLimit} value={text} onChange={(e) => setText(e.target.value)} onKeyDown={submitKeys(submit, onCancel, true)} />
        </Field>
        <Field label="Under">
          <ParentSelect parents={parents} value={parent} onChange={setParentId} />
        </Field>
        <Field label="Repo">
          <Select value={repo} onValueChange={setRepo}>
            <SelectTrigger size="sm" variant="outline" aria-label="Repo the task works in" className="w-full font-normal">
              <SelectValue placeholder="Pick a repo" />
            </SelectTrigger>
            <SelectContent position="popper" align="start">
              {repos.map((r) => (
                <SelectItem key={r.name} value={r.name}>
                  {r.name}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </Field>
        <Actions className="mt-0">
          <Action keyLabel="⏎" label={sending ? "Filing…" : "File the task"} primary disabled={!ready} onClick={() => void submit()} />
          <Action keyLabel="esc" label="Cancel" disabled={sending} onClick={onCancel} />
        </Actions>
        <p className="-mt-2 text-[12px] text-muted-foreground">⌘⏎ files it from the details box</p>
        {why && <ErrorText className="mt-0">{why}</ErrorText>}
        {error && <ErrorText className="mt-0">{error}</ErrorText>}
      </div>
    </div>
  );
}
