import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Textarea } from "@/components/ui/textarea";
import { type ChatRepo, createParent, type Parent, setParentRepo, trackParent, untrackParent } from "~/api/client";
import { keys, useParents, useRepos } from "~/api/queries";
import { Action, Actions, ErrorText } from "~/components/requests/common";
import { Field, submitKeys } from "./fields";
import { parentLabel, textLimit, titleLimit, tracked } from "./parents";

interface Props {
  onCancel: () => void;
}

type Mode = "track" | "create";

// another is the project choice that takes a URL or slug ID instead of a
// tracked project.
const another = "another";

// ParentForm lists the tracked parents, each of which can be untracked, and
// tracks a parent issue or project, or files a new parent issue in a project
// and tracks it, so Todo tickets under it become tasks. It stays open after
// one, for the next.
export function ParentForm({ onCancel }: Props) {
  const client = useQueryClient();
  const parents = useParents();
  const repos = useRepos().data ?? [];
  const all = tracked(parents.data ?? []);
  const projects = all.filter((p) => p.kind === "project");
  const [mode, setMode] = useState<Mode>("track");
  const [ref, setRef] = useState("");
  const [title, setTitle] = useState("");
  const [text, setText] = useState("");
  const [picked, setPicked] = useState("");
  const [projectRef, setProjectRef] = useState("");
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");
  const [done, setDone] = useState("");
  // The first tracked project, until Ben picks; another when none is tracked.
  const choice = picked || projects[0]?.id || another;
  const project = choice === another ? projectRef.trim() : choice;
  const ready = !sending && (mode === "track" ? ref.trim() !== "" : title.trim() !== "" && project !== "");

  const submit = async () => {
    if (!ready) return;
    setSending(true);
    setError("");
    setDone("");
    try {
      let p: Parent;
      if (mode === "track") {
        p = await trackParent(ref.trim());
        setRef("");
        setDone(`Tracking ${parentLabel(p)}`);
      } else {
        p = await createParent({ title: title.trim(), description: text.trim(), project });
        setTitle("");
        setText("");
        setDone(`Filed ${parentLabel(p)} in Backlog, and tracking it`);
      }
      await refresh();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setSending(false);
    }
  };

  const refresh = () => Promise.all([client.invalidateQueries({ queryKey: keys.parents }), client.invalidateQueries({ queryKey: keys.view })]);

  const untrack = async (p: Parent) => {
    setError("");
    setDone("");
    try {
      await untrackParent(p.id);
      setDone(`Stopped tracking ${parentLabel(p)}; its tasks stay as they are. Track it again to undo`);
      await refresh();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  const changeRepo = async (p: Parent, repo: string) => {
    setError("");
    setDone("");
    try {
      const updated = await setParentRepo(p.id, repo);
      setDone(`${parentLabel(updated)}'s tickets without a repo: label now run in ${updated.repo || "the default repo"}`);
      await refresh();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  const switchTo = (m: string) => {
    setMode(m as Mode);
    setError("");
    setDone("");
  };

  return (
    <div className="no-scrollbar h-full overflow-y-auto px-6 pt-5 pb-8">
      <h2 className="text-page font-medium text-blue-800 dark:text-white">Parents</h2>
      <p className="mt-1.5 text-note text-muted-foreground">
        Each Todo ticket under a tracked parent, with no sub-issues, becomes a queued task. It runs in its parent's repo, unless its own repo: label names
        another.
      </p>
      <ParentList
        parents={all}
        repos={repos}
        loading={parents.isPending}
        loadError={parents.error?.message ?? ""}
        onUntrack={(p) => void untrack(p)}
        onRepo={(p, repo) => void changeRepo(p, repo)}
      />
      <h3 className="mt-6 text-body font-medium">Add a parent</h3>
      <Tabs value={mode} onValueChange={switchTo} className="mt-3">
        <TabsList>
          <TabsTrigger value="track">Track one in Linear</TabsTrigger>
          <TabsTrigger value="create">File a new one</TabsTrigger>
        </TabsList>
      </Tabs>
      <div className="mt-5 grid max-w-xl gap-4">
        {mode === "track" ? (
          <Field label="Ticket, or project URL">
            <Input
              key="ref"
              inputSize="sm"
              autoFocus
              placeholder="ENG-123"
              value={ref}
              onChange={(e) => setRef(e.target.value)}
              onKeyDown={submitKeys(submit, onCancel)}
            />
          </Field>
        ) : (
          <>
            <Field label="Title">
              <Input
                key="title"
                inputSize="sm"
                autoFocus
                maxLength={titleLimit}
                value={title}
                onChange={(e) => setTitle(e.target.value)}
                onKeyDown={submitKeys(submit, onCancel)}
              />
            </Field>
            <Field label="Description (optional)">
              <Textarea rows={4} maxLength={textLimit} value={text} onChange={(e) => setText(e.target.value)} onKeyDown={submitKeys(submit, onCancel, true)} />
            </Field>
            <Field label="In project">
              <Select value={choice} onValueChange={setPicked}>
                <SelectTrigger size="sm" variant="outline" className="w-full min-w-0 font-normal">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent position="popper" align="start">
                  {projects.map((p) => (
                    <SelectItem key={p.id} value={p.id}>
                      {p.title}
                    </SelectItem>
                  ))}
                  <SelectItem value={another}>Another project…</SelectItem>
                </SelectContent>
              </Select>
            </Field>
            {choice === another && (
              <Field label="Project URL or slug ID">
                <Input
                  inputSize="sm"
                  placeholder="https://linear.app/…/project/…"
                  value={projectRef}
                  onChange={(e) => setProjectRef(e.target.value)}
                  onKeyDown={submitKeys(submit, onCancel)}
                />
              </Field>
            )}
          </>
        )}
        <Actions className="mt-0">
          <Action
            keyLabel="⏎"
            label={mode === "track" ? (sending ? "Tracking…" : "Track") : sending ? "Filing…" : "File and track"}
            primary
            disabled={!ready}
            onClick={() => void submit()}
          />
          <Action keyLabel="esc" label="Close" disabled={sending} onClick={onCancel} />
        </Actions>
        {mode === "create" && <p className="-mt-2 text-meta text-muted-foreground">Filed in Backlog, so it never becomes a task itself. ⌘⏎ files it from the description</p>}
        {done && <p className="-mt-1 text-note text-muted-foreground">{done}</p>}
        {error && <ErrorText className="mt-0">{error}</ErrorText>}
      </div>
    </div>
  );
}

interface ListProps {
  parents: Parent[];
  repos: ChatRepo[];
  loading: boolean;
  loadError: string;
  onUntrack: (p: Parent) => void;
  onRepo: (p: Parent, repo: string) => void;
}

// defaultRepo is the repo choice that clears a parent's repo, since a select
// item can't have an empty value.
const defaultRepo = " default";

function defaultLabel(repos: ChatRepo[]): string {
  const def = repos.find((r) => r.default)?.name;
  return def ? `default (${def})` : "default";
}

function openTasks(n = 0): string {
  return n === 1 ? "1 open task" : `${n} open tasks`;
}

// ParentList is the tracked parents, the longest tracked first, with how many
// of each one's tasks are open and the repo its tickets run in.
function ParentList({ parents, repos, loading, loadError, onUntrack, onRepo }: ListProps) {
  const [confirming, setConfirming] = useState("");
  if (loadError) return <ErrorText>Can't load the parents: {loadError}</ErrorText>;
  if (loading) return <p className="mt-4 text-note text-muted-foreground">Loading…</p>;
  if (parents.length === 0) return <p className="mt-4 text-note text-muted-foreground">No parents are tracked yet.</p>;
  return (
    <ul className="mt-4 max-w-xl divide-y rounded-md border">
      {parents.map((p) => (
        <li key={p.id} className="flex items-center gap-3 px-3 py-2 text-note">
          <span className="w-20 shrink-0 font-mono text-meta text-muted-foreground">{p.ticket ?? "project"}</span>
          <span className="min-w-0 flex-1 truncate" title={p.title}>
            {p.title}
          </span>
          <span className="shrink-0 text-meta text-muted-foreground">{openTasks(p.open_tasks)}</span>
          <Select value={p.repo || defaultRepo} onValueChange={(v) => onRepo(p, v === defaultRepo ? "" : v)}>
            <SelectTrigger size="sm" variant="outline" aria-label={`Repo ${parentLabel(p)}'s tickets run in`} className="w-40 shrink-0 font-normal">
              <SelectValue />
            </SelectTrigger>
            <SelectContent position="popper" align="end">
              <SelectItem value={defaultRepo}>{defaultLabel(repos)}</SelectItem>
              {repos.map((r) => (
                <SelectItem key={r.name} value={r.name}>
                  {r.name}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          {confirming === p.id ? (
            <span className="flex shrink-0 gap-1.5">
              <Action
                label="Untrack"
                primary
                onClick={() => {
                  setConfirming("");
                  onUntrack(p);
                }}
              />
              <Action label="Keep" onClick={() => setConfirming("")} />
            </span>
          ) : (
            <Action label="Untrack" className="shrink-0" onClick={() => setConfirming(p.id)} />
          )}
        </li>
      ))}
    </ul>
  );
}
