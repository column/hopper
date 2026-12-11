import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type Answer, answer, deleteComment, draftComment, editComment, getConfigSettings, getDocRaw, getGrants, getRun, getTask, getTaskRuns, getView, listParents, listRepos, listRuns, type Request, resolveThread, sendComments } from "./client";

export const keys = {
  settings: ["settings"] as const,
  view: ["view"] as const,
  tasks: ["task"] as const,
  task: (id: string) => ["task", id] as const,
  runs: ["runs"] as const,
  run: (id: string) => ["runs", "one", id] as const,
  taskRuns: (taskId: string) => ["runs", "task", taskId] as const,
  doc: (id: string) => ["doc", id] as const,
  parents: ["parents"] as const,
  runGrants: ["run_grants"] as const,
  repos: ["repos"] as const,
};

// prReread is how often the view is read again while a PR is open: the
// watcher's reads of an unchanged PR raise no event, and the stage chip
// judges whether they stopped by when the last one was.
const prReread = 60_000;

export function useView() {
  return useQuery({
    queryKey: keys.view,
    queryFn: ({ signal }) => getView(signal),
    refetchInterval: (q) => (q.state.data?.rows.some((r) => r.pr?.state === "open") ? prReread : false),
  });
}

export function useTask(id: string | undefined) {
  return useQuery({ queryKey: keys.task(id ?? ""), queryFn: ({ signal }) => getTask(id!, signal), enabled: !!id });
}

// useDocRaw reads a doc's text. A doc never changes once written.
export function useDocRaw(id: string | undefined) {
  return useQuery({ queryKey: keys.doc(id ?? ""), queryFn: ({ signal }) => getDocRaw(id!, signal), enabled: !!id, staleTime: Infinity });
}

export function useParents() {
  return useQuery({ queryKey: keys.parents, queryFn: ({ signal }) => listParents(signal) });
}

export function useConfigSettings() {
  return useQuery({ queryKey: keys.settings, queryFn: ({ signal }) => getConfigSettings(signal), retry: false });
}

export function useRepos() {
  return useQuery({ queryKey: keys.repos, queryFn: ({ signal }) => listRepos(signal), staleTime: Infinity, retry: false });
}

export function useRunList() {
  return useQuery({ queryKey: [...keys.runs, "list"], queryFn: ({ signal }) => listRuns(signal) });
}

export function useRun(id: string) {
  return useQuery({ queryKey: keys.run(id), queryFn: ({ signal }) => getRun(id, signal) });
}

export function useTaskRuns(taskId: string) {
  return useQuery({ queryKey: keys.taskRuns(taskId), queryFn: ({ signal }) => getTaskRuns(taskId, signal) });
}

// useGrants is the grant requests waiting on Ben and the grants in force.
export function useGrants() {
  return useQuery({ queryKey: keys.runGrants, queryFn: ({ signal }) => getGrants(signal) });
}

// useAnswer sends an answer; the view and the task refresh once it lands.
export function useAnswer() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ request, a }: { request: Request; a: Answer }) => answer(request.id, a),
    onSettled: () => {
      void client.invalidateQueries({ queryKey: keys.view });
      void client.invalidateQueries({ queryKey: keys.tasks });
    },
  });
}

export type CommentChange =
  | { op: "draft"; d: Parameters<typeof draftComment>[0] }
  | { op: "edit"; id: string; body: string }
  | { op: "delete"; id: string }
  | { op: "resolve"; id: string };

// useCommentChange drafts, edits, deletes or resolves a comment; the task, and
// with it its threads, refreshes once it lands.
export function useCommentChange(taskId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (c: CommentChange): Promise<unknown> => {
      switch (c.op) {
        case "draft":
          return draftComment(c.d);
        case "edit":
          return editComment(c.id, c.body);
        case "delete":
          return deleteComment(c.id);
        case "resolve":
          return resolveThread(c.id);
      }
    },
    onSettled: () => client.invalidateQueries({ queryKey: keys.task(taskId) }),
  });
}

// useSendComments sends Ben's drafts; the task and the queue refresh once it
// lands, since a review card it answers leaves the queue.
export function useSendComments(taskId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () => sendComments(taskId),
    onSettled: () => {
      void client.invalidateQueries({ queryKey: keys.task(taskId) });
      void client.invalidateQueries({ queryKey: keys.view });
      void client.invalidateQueries({ queryKey: keys.tasks });
    },
  });
}
