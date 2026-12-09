export type State = "needs you" | "working" | "waiting";

export type RequestType = "question" | "review" | "run";

export interface Request {
  id: string;
  task_id: string;
  type: RequestType;
  payload: unknown;
  state: string;
  raised_by: "agent" | "daemon";
  created_at: string;
  title: string;
  choices: string[];
}

export interface Row {
  id: string;
  kind: string;
  title: string;
  ticket?: string;
  stage?: string;
  state: State;
  reason: string;
  since: string;
  created_at: string;
  brief_stale?: boolean;
  requests: Request[];
  actions: string[];
}

export interface View {
  seq: number;
  rows: Row[];
}

export interface Brief {
  goal: string;
  status: string;
  done: string[] | null;
  next: string[] | null;
  decided: string[] | null;
  stale: boolean;
  updated_at?: string;
}

export interface Session {
  id: string;
  task_id: string;
  role: "main" | "review";
  turn_state: "idle" | "running";
  created_at: string;
}

export interface TaskDetail {
  seq: number;
  task: Row;
  brief: Brief | null;
  sessions: Session[];
}

export interface Question {
  text: string;
  options: string[];
  context?: string;
}

export interface Review {
  summary: string;
  next?: string;
}

export interface RunRequest {
  site: string;
  reason: string;
  steps: unknown[];
}

export type Answer = { option: number } | { text: string };

export interface Link {
  connected: boolean;
  error?: string;
}

export interface Change {
  seq: number;
  task_id?: string;
  type: string;
}

export type BastionState = "down" | "starting" | "up" | "lost" | "stopping";

export interface BastionStatus {
  state: BastionState;
  expires_at?: string;
  idle_stop_at?: string;
  queued: number;
  running: number;
  knows_targets: boolean;
  message?: string;
  problem?: string;
  pin_prompt?: string;
}

// RunSummary is the part of a laptop run the page reads so far.
export interface RunSummary {
  id: string;
  site: string;
  next: number;
  problem?: string;
}

export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
  ) {
    super(message);
  }
}

async function call<T>(path: string, init?: RequestInit): Promise<T> {
  const resp = await fetch(path, { ...init, headers: { "Content-Type": "application/json", ...init?.headers } });
  const body = await resp.text();
  let parsed: unknown;
  try {
    parsed = JSON.parse(body);
  } catch {
    throw new ApiError(resp.status, "invalid_reply", body.trim() || resp.statusText);
  }
  if (!resp.ok) {
    const err = parsed as { code?: string; message?: string };
    throw new ApiError(resp.status, err.code ?? "error", err.message ?? resp.statusText);
  }
  return parsed as T;
}

export function getView(): Promise<View> {
  return call<View>("/api/view");
}

export function getTask(id: string): Promise<TaskDetail> {
  return call<TaskDetail>(`/api/tasks/${encodeURIComponent(id)}`);
}

export function answer(requestId: string, a: Answer): Promise<unknown> {
  return call(`/api/requests/${encodeURIComponent(requestId)}/answer`, {
    method: "POST",
    body: JSON.stringify(a),
  });
}

export function getBastion(): Promise<BastionStatus> {
  return call<BastionStatus>("/api/bastion");
}

export function bastionAction(action: "start" | "stop" | "decline"): Promise<BastionStatus> {
  return call<BastionStatus>(`/api/bastion/${action}`, { method: "POST", body: "{}" });
}

export function enterPIN(pin: string): Promise<BastionStatus> {
  return call<BastionStatus>("/api/bastion/pin", { method: "POST", body: JSON.stringify({ pin }) });
}

export function listRuns(): Promise<RunSummary[]> {
  return call<RunSummary[]>("/api/runs");
}

export interface StreamHandlers {
  open: () => void;
  closed: () => void;
  link: (l: Link) => void;
  change: (c: Change) => void;
  bastion: (b: BastionStatus) => void;
}

export function subscribe(h: StreamHandlers): () => void {
  const source = new EventSource("/api/events");
  source.onopen = h.open;
  source.onerror = h.closed;
  source.addEventListener("link", (e) => h.link(JSON.parse((e as MessageEvent).data)));
  source.addEventListener("change", (e) => h.change(JSON.parse((e as MessageEvent).data)));
  source.addEventListener("bastion", (e) => h.bastion(JSON.parse((e as MessageEvent).data)));
  return () => source.close();
}
