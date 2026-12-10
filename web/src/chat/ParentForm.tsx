import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Textarea } from "@/components/ui/textarea";
import { createParent, type Parent, trackParent } from "~/api/client";
import { keys, useParents } from "~/api/queries";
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

// ParentForm tracks a parent issue or project, or files a new parent issue in
// a project and tracks it, so Todo tickets under it become tasks. It stays
// open after one, for the next.
export function ParentForm({ onCancel }: Props) {
  const client = useQueryClient();
  const projects = tracked(useParents().data ?? []).filter((p) => p.kind === "project");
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
      await Promise.all([client.invalidateQueries({ queryKey: keys.parents }), client.invalidateQueries({ queryKey: keys.view })]);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setSending(false);
    }
  };

  const switchTo = (m: string) => {
    setMode(m as Mode);
    setError("");
    setDone("");
  };

  return (
    <div className="no-scrollbar h-full overflow-y-auto px-6 pt-5 pb-8">
      <h2 className="text-[20px] leading-[1.2] font-medium tracking-[-0.022em] text-blue-800 dark:text-white">New parent</h2>
      <p className="mt-1.5 text-[13px] text-muted-foreground">
        Each Todo ticket under a tracked parent, with no sub-issues, becomes a queued task.
      </p>
      <Tabs value={mode} onValueChange={switchTo} className="mt-4">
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
        {mode === "create" && <p className="-mt-2 text-[12px] text-muted-foreground">Filed in Backlog, so it never becomes a task itself. ⌘⏎ files it from the description</p>}
        {done && <p className="-mt-1 text-[13px] text-muted-foreground">{done}</p>}
        {error && <ErrorText className="mt-0">{error}</ErrorText>}
      </div>
    </div>
  );
}
