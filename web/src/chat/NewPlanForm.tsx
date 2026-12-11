import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";
import { createPlan, type Row } from "~/api/client";
import { keys, useParents, useRepos } from "~/api/queries";
import { Action, Actions, ErrorText } from "~/components/requests/common";
import { Field, ParentSelect, submitKeys } from "./fields";
import { firstParent, planBlocked, textLimit, titleLimit, tracked } from "./parents";

// noRepo is the repo picker's value for a plan that works in a scratch
// directory; a select item cannot be empty.
const noRepo = "-";

interface Props {
  // The task selected when Ben opened the form; its parent is the default.
  selected: Row | null;
  onStarted: (row: Row) => void;
  onCancel: () => void;
}

// NewPlanForm starts a plan: its ticket is filed in Backlog under the parent
// or project and tracked, and its agent shapes the work from the prompt.
export function NewPlanForm({ selected, onStarted, onCancel }: Props) {
  const client = useQueryClient();
  const parentsQuery = useParents();
  const parents = tracked(parentsQuery.data ?? []);
  const repos = useRepos().data ?? [];
  const [title, setTitle] = useState("");
  const [prompt, setPrompt] = useState("");
  const [parentId, setParentId] = useState("");
  const [repo, setRepo] = useState(noRepo);
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");
  const [tried, setTried] = useState(false);
  const parent = parentId || firstParent(parents, selected);
  const blocked = parentsQuery.isPending ? "" : planBlocked(title, prompt, parent, parentsQuery.error?.message);
  const ready = !parentsQuery.isPending && blocked === "" && !sending;
  const why = blocked && (tried || title.trim() !== "") ? blocked : "";

  const submit = async () => {
    setTried(true);
    if (!ready) return;
    setSending(true);
    setError("");
    try {
      const row = await createPlan({ title: title.trim(), text: prompt.trim(), parent, repo: repo === noRepo ? "" : repo });
      await client.invalidateQueries({ queryKey: keys.view });
      onStarted(row);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      setSending(false);
    }
  };

  return (
    <div className="no-scrollbar h-full overflow-y-auto px-6 pt-5 pb-8">
      <h2 className="text-page font-medium text-blue-800 dark:text-white">New plan</h2>
      <p className="mt-1.5 text-note text-muted-foreground">
        Files the plan's ticket in Backlog under the parent, and starts its agent. You approve the plan, then its tickets.
      </p>
      <div className="mt-5 grid max-w-xl gap-4">
        <Field label="Title">
          <Input inputSize="sm" autoFocus maxLength={titleLimit} value={title} onChange={(e) => setTitle(e.target.value)} onKeyDown={submitKeys(submit, onCancel)} />
        </Field>
        <Field label="What to plan">
          <Textarea rows={6} maxLength={textLimit} value={prompt} onChange={(e) => setPrompt(e.target.value)} onKeyDown={submitKeys(submit, onCancel, true)} />
        </Field>
        <Field label="Under">
          <ParentSelect parents={parents} value={parent} onChange={setParentId} />
        </Field>
        <Field label="Repo">
          <Select value={repo} onValueChange={setRepo}>
            <SelectTrigger size="sm" variant="outline" aria-label="Repo the plan works in" className="w-full font-normal">
              <SelectValue />
            </SelectTrigger>
            <SelectContent position="popper" align="start">
              <SelectItem value={noRepo}>None: a scratch directory</SelectItem>
              {repos.map((r) => (
                <SelectItem key={r.name} value={r.name}>
                  {r.name}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </Field>
        <Actions className="mt-0">
          <Action keyLabel="⏎" label={sending ? "Starting…" : "Start the plan"} primary disabled={!ready} onClick={() => void submit()} />
          <Action keyLabel="esc" label="Cancel" disabled={sending} onClick={onCancel} />
        </Actions>
        <p className="-mt-2 text-meta text-muted-foreground">⌘⏎ starts it from the prompt box</p>
        {why && <ErrorText className="mt-0">{why}</ErrorText>}
        {error && <ErrorText className="mt-0">{error}</ErrorText>}
      </div>
    </div>
  );
}
