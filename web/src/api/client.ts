import type { Anchor } from "~/review/anchors";

export type State = "needs you" | "working" | "waiting";

export type RequestType = "question" | "review" | "run" | "run_grant" | "reviewers" | "merge" | "close" | "done" | "error" | "problem";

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
  repo?: string;
  parent_id?: string;
  pr_url?: string;
  stage?: string;
  state: State;
  reason: string;
  since: string;
  created_at: string;
  brief_stale?: boolean;
  requests: Request[];
  actions: string[];
  loop?: Loop;
  // The kinds of wait the task holds, such as a look ticket's "dev-server".
  waits?: string[];
  closed_at?: string;
  pr?: PRView;
  // opening_since is when the task moved to the pr stage, while its PR is not
  // open yet.
  opening_since?: string;
  // A task whose repo lands on main: the commit it landed as.
  landed_sha?: string;
  // step is where a ticket is on its path; a plan or chat has none.
  step?: Step;
  // ship_attempt counts the times its work set out to ship, and deploys are
  // where each attempt ended, oldest first.
  ship_attempt?: number;
  deploys?: Deploy[];
  // checks are what proves the ticket works once live, oldest first.
  checks?: Check[];
  settings?: TaskSettings;
  // A paused ticket of a plan: when and why. It stops at the end of its
  // turn, keeps its worktree, and waits to be resumed.
  paused_at?: string;
  pause_reason?: string;
}

// Step is where a ticket is on its one path.
export type Step = "todo" | "coding" | "shipping" | "validating" | "done";

// Deploy is where a ship attempt of a task ended: kind is deploy, land,
// merge, release or rollout; sha the commit that went live.
export interface Deploy {
  id: string;
  attempt: number;
  kind: string;
  sha?: string;
  ref?: string;
  at: string;
  note?: string;
}

// Check is something the coder runs against the live work, offset (in
// nanoseconds) after the deploy; due_at is set once the deploy dates it.
export interface Check {
  id: string;
  what: string;
  offset: number;
  state: CheckState;
  evidence?: string;
  deploy_id?: string;
  created_at: string;
  decided_at?: string;
  due_at?: string;
}

export type CheckState = "waiting" | "running" | "failed" | "passed" | "accepted" | "sent_back" | "cancelled";

// PRView is the task's PR as the GitHub watcher last read it, and what the
// task waits on in it. ci is none, pending, passing, failing or unknown
// (hopper can't read the checks); review is
// GitHub's reviewDecision; reviews are each reviewer's standing verdict.
export interface PRView {
  number: number;
  url: string;
  state: "open" | "merged" | "closed";
  ci: string;
  mergeable: string;
  review: string;
  reviewers: string[];
  reviews?: PRReview[];
  failing: string[];
  checked_at: string;
  waits: ("ci" | "reviewers" | "merge")[];
  // While a merged PR waits for its prod-live deploy: what the deploy bot
  // has said so far ("prod-live: api deployed, worker failed").
  prod_live?: string;
  // After this the read is stale: the watcher has not read the PR for
  // several polls.
  stale_after: string;
}

export interface PRReview {
  login: string;
  state: "APPROVED" | "CHANGES_REQUESTED";
}

// TaskSettings say whether the agent review runs and whether Ben is asked at
// each checkpoint; each starts from the daemon's config.
export interface TaskSettings {
  agent_review: boolean;
  before_pr: boolean;
  before_reviewers: boolean;
  before_merge: boolean;
}

export type SettingName = keyof TaskSettings;

// Loop is a task's agent review: the round in progress, whose move it is, and
// the rounds Ben allowed past the cap.
export interface Loop {
  round: number;
  phase: "agent" | "ben";
  waiting_on: "coder" | "reviewer" | "ben";
  extended: number;
}

export interface View {
  seq: number;
  rows: Row[];
  // groups are the task rows' IDs under their parent; parent is null for
  // the tasks under none.
  groups?: { parent: Parent | null; tasks: string[] }[];
  // laters are the tickets waiting in Backlog for their time, soonest first.
  laters?: Later[];
  // plans are the plans home lists; their tickets' rows are in rows too.
  plans?: PlanSummary[];
}

// PlanSummary is a plan as home lists it: the open plans, and a done one
// while a later check has one of its tickets open again.
export interface PlanSummary {
  task_id: string;
  ticket: string;
  title: string;
  stage: string;
  goal: string;
  where: string;
  next: string;
  auto: boolean;
  steps: { step: Step; count: number }[];
  // waiting counts the open cards for Ben on the plan and its tickets.
  waiting: number;
  pending_checks: string[];
  // tickets are its open tickets' task IDs, in the plan's order.
  tickets: string[];
  // reopened names a done plan's tickets a later check reopened.
  reopened: string[];
  // parent_id is the parent its tickets are filed under, closed ones too.
  parent_id?: string;
}

// Later is a ticket a task filed in Backlog for work that cannot happen now,
// which hopper moves to Todo at wake_at.
export interface Later {
  id: string;
  task_id: string;
  ticket: string;
  title: string;
  url?: string;
  parent_id: string;
  wake_at: string;
  state: "waiting" | "woken" | "dropped";
  note?: string;
  created_at: string;
}

// Parent is a Linear issue or project hopper files tasks under.
export interface Parent {
  id: string;
  ticket?: string;
  title: string;
  kind: "issue" | "project";
  tracked_at?: string;
  untracked_at?: string;
  // repo is where its tickets without a repo: label run; empty for the default.
  repo?: string;
  // open_tasks is how many of its tasks are open, on the parents list only.
  open_tasks?: number;
}

// QuickTask is a ticket Ben files from the page: its issue goes in Todo under
// a tracked parent, and its task is queued. repo is empty for the default.
export interface QuickTask {
  title: string;
  text: string;
  parent: string;
  repo: string;
}

// Promotion makes a chat a ticket under a parent issue or a project; with
// plan, it becomes a plan rather than a task.
export interface Promotion {
  title: string;
  parent?: string;
  project?: string;
  plan?: boolean;
}

export interface Brief {
  goal: string;
  status: string;
  // live and next are a ticket's: what is deployed, in the coder's words,
  // and the next step, which a plan has too.
  live?: string;
  next?: string;
  // where and decisions are a plan's: where it stands and its decisions so
  // far.
  where?: string;
  decisions?: Decision[] | null;
  todo: string[] | null;
  done: string[] | null;
  stale: boolean;
  updated_at?: string;
}

// Decision is one of a plan's decisions so far, which cards cite by id
// (D-3).
export interface Decision {
  id: string;
  text: string;
}

// Todo is one product-level step of a task's work.
export interface Todo {
  id: string;
  task_id: string;
  text: string;
  state: "not_started" | "in_progress" | "done" | "dropped";
  by: "agent" | "ben";
  note?: string;
  created_at: string;
}

export interface Session {
  id: string;
  task_id: string;
  role: "main" | "review";
  // tmux_name is set once the session's terminal is up.
  tmux_name?: string;
  turn_state: "idle" | "running";
  created_at: string;
}

export interface TaskDetail {
  seq: number;
  task: Row;
  brief: Brief | null;
  todos?: Todo[];
  sessions: Session[];
  links?: TaskLink[];
  clips?: Clip[];
  notes?: Note[];
  docs: Doc[];
  // Where closing moves the ticket, if anywhere, and whether it removes the
  // worktree hopper made.
  close_state?: string;
  close_removes?: boolean;
  // Why the task or chat cannot be closed by hand now; absent when it can.
  close_blocked?: string;
  threads?: Thread[];
  agents?: Agent[];
  harnesses?: string[];
  // models are the models each harness lists; a harness absent takes text.
  models?: Record<string, string[]>;
  // had_reviewer says the task has had a reviewer session, live or ended.
  had_reviewer?: boolean;
  // crit_port is the box port of the task's open Crit review.
  crit_port?: number;
  // conversation is a chat's or a plan's thread, oldest first.
  conversation?: Said[];
  // plan is a plan's doc, changelog and tickets.
  plan?: PlanView;
  // parent_plan is the plan a ticket belongs to, open or ended.
  parent_plan?: PlanRef;
}

export interface PlanRef {
  task_id: string;
  ticket: string;
  title: string;
}

// PlanView is a plan as its page shows it: what Ben asked, its plan doc and
// tickets doc, why its last filing failed, and every ticket under it.
export interface PlanView {
  prompt: string;
  doc_id?: string;
  tickets_doc_id?: string;
  filing_error?: string;
  filing?: boolean;
  // auto is Ben's auto mode: the planner decides suggestions itself.
  auto: boolean;
  changes: PlanChange[];
  tickets: PlanTicket[];
  // suggestions are what the plan's tickets proposed, newest first.
  suggestions: PlanSuggestion[];
  retro_doc_id?: string;
  // decided is what hopper decided for Ben on the plan, newest first.
  decided?: Decided[];
  // steps counts the tickets at each step, in step order.
  steps?: { step: Step; count: number }[];
  // looked_seq is the last snapshot the plan page showed Ben, and looked_at
  // when; recent is what happened to the tickets in the last two weeks,
  // newest first.
  looked_seq: number;
  looked_at?: string;
  recent?: PlanEvent[];
}

// PlanEvent is one outcome of a plan's ticket: a deploy (shipped), a check
// that passed (validated) or failed, or the ticket closed (done, dropped).
export interface PlanEvent {
  seq: number;
  at: string;
  kind: "shipped" | "validated" | "failed" | "done" | "dropped";
  ticket: string;
  task_id: string;
  text: string;
}

// Decided is one thing hopper decided for Ben on a plan: a card of the plan
// or of one of its tickets that it answered (card is the card's type), or a
// suggestion the planner decided in auto mode (card "suggestion"). link is
// the task's path on the page.
export interface Decided {
  at: string;
  // seq is the event that recorded the decision.
  seq: number;
  ticket?: string;
  task_id: string;
  request_id?: string;
  card: string;
  asked: string;
  chose: string;
  link: string;
}

// PlanSuggestion is a ticket's proposal to its plan: a new ticket, a change
// to one that has not started, or a design correction. request_id is the
// revision card it went to Ben on, and decided is set once the revision was
// approved: by Ben, or by the planner in auto mode (decided_by). verdict and
// reason are what the revision made of it.
export interface PlanSuggestion {
  id: string;
  kind: "ticket" | "change" | "design";
  from_task: string;
  from_ticket?: string;
  ticket?: string;
  what: string;
  why: string;
  at: string;
  request_id?: string;
  verdict?: "accepted" | "rejected";
  reason?: string;
  decided?: boolean;
  decided_by?: "ben" | "planner";
  decided_at?: string;
}

export interface PlanChange {
  at: string;
  note: string;
}

// PlanTicket is a ticket under a plan: id is its name in the plan, for one
// the plan filed. task_id and the fields after it are its task's, once
// ingest has made one.
export interface PlanTicket {
  id?: string;
  identifier: string;
  title: string;
  url?: string;
  repo?: string;
  hold?: boolean;
  blocked_by: string[];
  blocks: string[];
  task_id?: string;
  stage?: string;
  pr_url?: string;
  pr_number?: number;
  pr_state?: string;
  landed_sha?: string;
  closed?: boolean;
  // finished is the ticket's Linear state type, completed or canceled, once
  // Linear has it finished.
  finished?: string;
  pause_reason?: string;
  step?: Step;
  // pending_checks are when its later checks come due, soonest first.
  pending_checks?: string[];
  // plan marks a sub-plan: a plan filed under this plan's ticket, with its
  // own page and cards.
  plan?: boolean;
  // check_states are its checks' states, oldest first, kept once closed.
  check_states?: CheckState[];
}

// Said is one entry of a chat's or a plan's thread: a message Ben sent,
// queued until the agent's turn is free, the last thing the agent said in a
// turn, or on a plan hopper's message that woke its agent (kind says which).
export interface Said {
  id: string;
  by: "ben" | "agent" | "hopper";
  body: string;
  at: string;
  queued?: boolean;
  kind?: string;
}

// TaskLink is a link on a task: its PR, or one an agent added. text is the label,
// or the host and path. box_port is set for a localhost link, a server on the
// box that hopper up forwards to the laptop.
export interface TaskLink {
  url: string;
  text: string;
  source: "agent" | "pr";
  box_port?: number;
}

// Clip is text an agent left on its task for Ben to copy to his laptop, such
// as a Slack message. The label is unique on the task.
export interface Clip {
  label: string;
  text: string;
}

// Note is something from outside hopper on a task, such as a Linear comment.
// It reaches the agent only if Ben sends it; a nudged one the agent was told
// to read in its ticket.
export interface Note {
  id: string;
  source: string;
  author?: string;
  body: string;
  url?: string;
  state: "new" | "sent" | "dismissed" | "nudged" | "rerun" | "info";
  created_at: string;
}

// Doc is a file the daemon keeps for a task: a diff snapshot, or a markdown
// file or image an agent showed.
export interface Doc {
  id: string;
  task_id: string;
  kind: "diff" | "markdown" | "image";
  title: string;
  round: number;
  created_at: string;
  // hidden_at is when the doc was put away; a hidden doc is listed only
  // under Hidden, where it can be shown again.
  hidden_at?: string;
}

export type { Anchor };

export type CommentState = "draft" | "sending" | "sent" | "answered" | "resolved";

export interface Comment {
  id: string;
  thread_id: string;
  body: string;
  author: "ben" | "coder";
  state: CommentState;
  round: number;
  created_at: string;
}

// Thread is Ben's comment on a doc and the replies to it. Its state is its
// first comment's, except that a reply from Ben not yet answered reopens it.
export interface Thread {
  id: string;
  doc_id: string;
  anchor: Anchor;
  quote: string;
  round: number;
  state: CommentState;
  comments: Comment[];
}

export type Role = Session["role"];

export type AgentState = "starting" | "working" | "idle" | "stopped" | "gave_up";

// Agent is who holds a task's role, and where its session stands.
export interface Agent {
  role: Role;
  harness: string;
  model?: string;
  state: AgentState;
}

// ErrorShape is the daemon saying it stopped restarting a role's session.
export interface ErrorShape {
  what: string;
  tried: string;
  role: Role;
}

export interface Question {
  text: string;
  options: string[];
  context?: string;
  // Set on a question the daemon raised and acts on; it takes an option only.
  action?: string;
}

export interface ReviewItem {
  kind: "doc" | "diff" | "pr" | "url";
  title?: string;
  doc_id?: string;
  url?: string;
}

export interface Review {
  summary: string;
  next?: string;
  items?: ReviewItem[];
  // Round of Ben's review at a checkpoint; set with checkpoint.
  round?: number;
  // Set on a card the daemon raised at a point in the flow, and acts on.
  checkpoint?: "before_pr";
  // Set on a before_pr card of a repo that lands on main with no PR.
  lands?: boolean;
  // Set on a before_pr card of a plan's look ticket: Ben looks at its dev
  // server, among the task's links, before it ships.
  look?: boolean;
  // stage and options are set on a card the agent raised with hopper ready:
  // the stage the task is ready for, and the choices Ben sees.
  stage?: "coding" | "review" | "ben" | "merge" | "close";
  options?: { label: string; action: string }[];
}

export interface Resolved {
  account_id?: string;
  account_name?: string;
  role?: string;
  region?: string;
  context?: string;
  cluster?: string;
  server?: string;
  namespace?: string;
  // Where an http step's call goes.
  url?: string;
}

// ScriptView is a script step in full: the file bash runs, its text, and
// every file it runs beside.
export interface ScriptView {
  file: string;
  text: string;
  files: { name: string; size: number }[];
}

export interface HTTPView {
  method: string;
  url: string;
  body?: string;
}

export type StepState = "awaiting approval" | "approved" | "running" | "succeeded" | "failed" | "denied" | "skipped" | "omitted" | "unknown";

export interface StepStatus {
  step: number;
  title?: string;
  run_id: string;
  tool: string;
  action?: string;
  argv?: string[];
  resolved?: Resolved;
  capture?: Record<string, string>;
  // The names this step reads from earlier steps' captures.
  uses?: string[];
  state: StepState;
  exit_code?: number;
  started_at?: string;
  ended_at?: string;
  summary?: string;
  output_dir?: string;
  reported: boolean;
  script?: ScriptView;
  http?: HTTPView;
  // No grant can cover this step, so Ben approves it every time.
  never_grantable?: boolean;
  // The summary looked like a card number or a credential, so the agent was
  // told only that it was withheld.
  withheld?: boolean;
  // The grant that approved the step, if one did.
  run_grant_id?: string;
  // How the step was decided: approved, denied, omitted, allowlisted, or
  // plan_read when hopper started it with no card as a plan's read.
  decision?: string;
  // The saved plan a terraform apply applies.
  plan?: PlanView;
}

// PlanView is the plan a terraform apply applies, with what the plan
// printed, as the devbox keeps it. cut is set when its start is gone.
export interface PlanView {
  run: string;
  step: number;
  sha256: string;
  output: string;
  cut?: boolean;
}

// RunStatus is a run as this laptop composed and resolved it.
export interface RunStatus {
  id: string;
  task_id: string;
  session_id?: string;
  created_at: string;
  decided_at?: string;
  site: string;
  // The agent's short account of what the run does and why.
  summary: string;
  digest?: string;
  problem?: string;
  // What Ben should know before approving the steps left.
  warning?: string;
  // The tailnet its cluster steps need, and why an approved step waits for it.
  tailnet?: string;
  waiting?: string;
  switch?: PendingSwitch;
  next: number;
  steps: StepStatus[];
}

export function finalState(s: StepState): boolean {
  return s === "succeeded" || s === "failed" || s === "denied" || s === "skipped" || s === "omitted" || s === "unknown";
}

// An answer is an option, text, or both; a reviewers card adds its picks.
export type Answer = { option: number; text?: string; picks?: string[] } | { text: string };

// PRLink is the pull request a PR card is about.
export interface PRLink {
  number: number;
  url: string;
  title?: string;
}

export interface ReviewersCard {
  pr: PRLink;
  ci: string;
  suggested: string[];
  reviewbot: boolean;
  // people: reviewbot can't settle the PR, so only people are suggested.
  people?: boolean;
  why: string;
  key: string;
}

export interface MergeCard {
  pr: PRLink;
  ci: string;
  approvals: string[];
  summary: string;
  head: string;
  key: string;
}

// ProblemCard is the daemon saying what it cannot do without Ben, and what
// would fix it. It closes itself once the problem is gone.
export interface ProblemCard {
  problem: string;
  detail?: string;
  fix?: string;
  key: string;
}

// LandedCommit is the commit a task landed as on main, for a repo that lands
// with no PR.
export interface LandedCommit {
  sha: string;
  url?: string;
  deployed?: boolean;
}

// CloseCard is about a merged PR, or for a repo that lands on main, a landed
// commit; it has one or the other.
export interface CloseCard {
  pr?: PRLink;
  landed?: LandedCommit;
  ticket?: string;
  merged_at?: string;
  comment?: string;
  close_state?: string;
  key: string;
}

// DoneCard is a chat's agent saying every todo is finished.
export interface DoneCard {
  summary: string;
}

export interface Link {
  connected: boolean;
  error?: string;
}

export type SwitchMode = "ask" | "auto";

export interface PendingSwitch {
  to: string;
  runs: string[];
  drop_seconds: number;
  needs_click: boolean;
  switching: boolean;
}

export interface WaitingRun {
  run_id: string;
  tailnet: string;
  reason: string;
}

export interface TailnetView {
  current?: string;
  home: string;
  mode: SwitchMode;
  switched?: { from: string; to: string; at: string };
  batch?: string[];
  pending?: PendingSwitch;
  waiting?: WaitingRun[];
  // Steps of reads with no card waiting for the PCI tailnet, which only Ben's
  // key switches to.
  held?: number;
  held_runs?: string[];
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

export function getView(signal?: AbortSignal): Promise<View> {
  return call<View>("/api/view", { signal });
}

export function getTask(id: string, signal?: AbortSignal): Promise<TaskDetail> {
  return call<TaskDetail>(`/api/tasks/${encodeURIComponent(id)}`, { signal });
}

export function answer(requestId: string, a: Answer): Promise<unknown> {
  return call(`/api/requests/${encodeURIComponent(requestId)}/answer`, {
    method: "POST",
    body: JSON.stringify(a),
  });
}

// getUnpushed says what work closing the task by hand would delete with its
// worktree; empty when there is none.
export function getUnpushed(taskId: string, signal?: AbortSignal): Promise<{ unpushed: string }> {
  return call<{ unpushed: string }>(`/api/tasks/${encodeURIComponent(taskId)}/unpushed`, { signal });
}

// CloseOpts says what closing does with a worktree that holds unpushed work:
// keep it on disk, or discard it with the worktree.
export interface CloseOpts {
  keep_worktree?: boolean;
  discard?: boolean;
}

// closeTask closes a task with no open PR, as its close card would.
export function closeTask(taskId: string, opts: CloseOpts): Promise<unknown> {
  return call<unknown>(`/api/tasks/${encodeURIComponent(taskId)}/actions/close`, { method: "POST", body: JSON.stringify(opts) });
}

// closeChat ends a chat: its session stops and its worktree goes.
export function closeChat(chatId: string, opts: CloseOpts): Promise<unknown> {
  return call<unknown>(`/api/chats/${encodeURIComponent(chatId)}/close`, { method: "POST", body: JSON.stringify(opts) });
}

// createChat starts a chat in repo, or the default repo, claiming the repo's
// warm spare when one is ready.
export function createChat(repo = ""): Promise<Row> {
  return call<Row>("/api/tasks", { method: "POST", body: JSON.stringify({ kind: "chat", repo }) });
}

// ChatRepo is a repo a chat can start in; spare says one is kept warm for it.
export interface ChatRepo {
  name: string;
  default: boolean;
  spare: boolean;
}

// ConfigSetting is one key of the daemon's config file. A live one applies
// when saved; the rest at the daemon's next start, and running is the value
// it runs with until then when that differs.
export interface ConfigSetting {
  path: string[];
  group: string;
  label: string;
  help?: string;
  kind: "bool" | "int" | "duration" | "choice" | "choices" | "text" | "list";
  options?: string[];
  min?: number;
  live: boolean;
  basic?: boolean;
  value: boolean | number | string | string[];
  running?: boolean | number | string | string[];
}

export function getConfigSettings(signal?: AbortSignal): Promise<ConfigSetting[]> {
  return call<ConfigSetting[]>("/api/settings", { signal });
}

// setConfigSetting saves one setting and answers with every setting.
export function setConfigSetting(path: string[], value: ConfigSetting["value"]): Promise<ConfigSetting[]> {
  return call<ConfigSetting[]>("/api/settings", { method: "POST", body: JSON.stringify({ path, value }) });
}

// sendPageNote logs what the page reports about itself in the daemon's log.
export function sendPageNote(n: { note: string; task_id: string; fields: Record<string, string> }): Promise<unknown> {
  return call("/api/page-notes", { method: "POST", body: JSON.stringify(n) });
}

export function listRepos(signal?: AbortSignal): Promise<ChatRepo[]> {
  return call<ChatRepo[]>("/api/repos", { signal });
}

export function createQuickTask(q: QuickTask): Promise<Row> {
  return call<Row>("/api/tasks", { method: "POST", body: JSON.stringify({ kind: "task", ...q }) });
}

// NewPlan is a plan Ben starts: its ticket is filed in Backlog under parent
// (a tracked parent's or project's ID) and tracked; text is the prompt; repo
// is empty for a scratch directory.
export interface NewPlan {
  title: string;
  text: string;
  parent: string;
  repo: string;
}

export function createPlan(p: NewPlan): Promise<Row> {
  return call<Row>("/api/tasks", { method: "POST", body: JSON.stringify({ kind: "plan", ...p }) });
}

// makePlan makes a queued or coding task a plan on its ticket; note is what
// Ben wants from it, beside the ticket.
export function makePlan(taskId: string, note: string): Promise<Row> {
  return call<Row>(`/api/tasks/${encodeURIComponent(taskId)}/actions/plan`, { method: "POST", body: JSON.stringify({ note }) });
}

// say queues Ben's text for a chat's agent.
export function say(taskId: string, text: string): Promise<Row> {
  return call<Row>(`/api/tasks/${encodeURIComponent(taskId)}/actions/say`, { method: "POST", body: JSON.stringify({ text }) });
}

// ask queues Ben's question for the task's coder, which answers it with
// hopper answer.
export function promote(taskId: string, p: Promotion): Promise<Row> {
  return call<Row>(`/api/tasks/${encodeURIComponent(taskId)}/actions/promote`, { method: "POST", body: JSON.stringify(p) });
}

export function listParents(signal?: AbortSignal): Promise<Parent[]> {
  return call<Parent[]>("/api/parents", { signal });
}

// trackParent tracks a parent issue by its ticket (ENG-123), or a project by
// its URL or slug ID.
export function trackParent(ref: string): Promise<Parent> {
  return call<Parent>("/api/parents", { method: "POST", body: JSON.stringify({ ref }) });
}

// addTodo adds a todo Ben wrote to a task, and tells its agent.
export function addTodo(taskId: string, text: string): Promise<Todo> {
  return call<Todo>(`/api/tasks/${encodeURIComponent(taskId)}/actions/todo`, { method: "POST", body: JSON.stringify({ text }) });
}

// untrackParent stops ingest for a parent; its tasks stay as they are.
export function untrackParent(id: string): Promise<Parent> {
  return call<Parent>(`/api/parents/${encodeURIComponent(id)}`, { method: "DELETE" });
}

// setParentRepo sets the repo a parent's tickets without a repo: label run
// in; an empty repo is the default.
export function setParentRepo(id: string, repo: string): Promise<Parent> {
  return call<Parent>(`/api/parents/${encodeURIComponent(id)}/repo`, { method: "POST", body: JSON.stringify({ repo }) });
}

// laterAction moves a later's ticket to Todo now (wake), or stops hopper
// moving it (drop), leaving the ticket where it is.
export function laterAction(id: string, action: "wake" | "drop"): Promise<Later> {
  return call<Later>(`/api/laters/${encodeURIComponent(id)}/${action}`, { method: "POST" });
}

// NewParent is a parent issue Ben files in a project: a tracked one's ID or
// title, or any one's URL or slug ID.
export interface NewParent {
  title: string;
  description: string;
  project: string;
}

// createParent files the parent issue in Backlog and tracks it.
export function createParent(p: NewParent): Promise<Parent> {
  return call<Parent>("/api/parents/create", { method: "POST", body: JSON.stringify(p) });
}

// uploadImage saves an image Ben dropped or pasted into a session's terminal
// on the box, and returns where.
export function uploadImage(sessionId: string, image: Blob): Promise<{ path: string }> {
  return call<{ path: string }>(`/api/sessions/${encodeURIComponent(sessionId)}/uploads`, {
    method: "POST",
    body: image,
    headers: { "Content-Type": image.type || "application/octet-stream" },
  });
}

export function setSetting(taskId: string, setting: SettingName, on: boolean): Promise<TaskSettings> {
  return call<TaskSettings>(`/api/tasks/${encodeURIComponent(taskId)}/settings`, { method: "POST", body: JSON.stringify({ setting, on }) });
}

export function setDocHidden(id: string, hidden: boolean): Promise<Doc> {
  return call<Doc>(`/api/docs/${encodeURIComponent(id)}/hidden`, { method: "POST", body: JSON.stringify({ hidden }) });
}

export function removeLink(taskId: string, url: string): Promise<unknown> {
  return call(`/api/tasks/${encodeURIComponent(taskId)}/links/remove`, { method: "POST", body: JSON.stringify({ url }) });
}

// settlePRComments sends the task's new PR comments to the coder, or
// dismisses them.
export function settlePRComments(taskId: string, send: boolean): Promise<{ settled: number }> {
  return call<{ settled: number }>(`/api/tasks/${encodeURIComponent(taskId)}/pr-comments`, { method: "POST", body: JSON.stringify({ send }) });
}

export function removeClip(taskId: string, label: string): Promise<unknown> {
  return call(`/api/tasks/${encodeURIComponent(taskId)}/clips/remove`, { method: "POST", body: JSON.stringify({ label }) });
}

export function draftComment(d: { doc_id?: string; thread_id?: string; anchor?: Anchor; quote?: string; body: string }): Promise<Comment> {
  return call<Comment>("/api/comments", { method: "POST", body: JSON.stringify(d) });
}

export function editComment(id: string, body: string): Promise<Comment> {
  return call<Comment>(`/api/comments/${encodeURIComponent(id)}`, { method: "PATCH", body: JSON.stringify({ body }) });
}

export function resolveThread(id: string): Promise<Comment> {
  return call<Comment>(`/api/comments/${encodeURIComponent(id)}`, { method: "PATCH", body: JSON.stringify({ state: "resolved" }) });
}

// sendComments sends Ben's drafts: as his answer to the task's open review
// card, or straight to its agent when none is open.
export function sendComments(taskId: string): Promise<unknown> {
  return call(`/api/tasks/${encodeURIComponent(taskId)}/comments/send`, { method: "POST" });
}

export function deleteComment(id: string): Promise<unknown> {
  return call(`/api/comments/${encodeURIComponent(id)}`, { method: "DELETE" });
}

// CritReview is the task's review in Crit: url is the laptop's forward to
// crit on the box, for the open review card.
export interface CritReview {
  url: string;
  card: string;
}

export function openCrit(taskId: string): Promise<CritReview> {
  return call<CritReview>(`/api/tasks/${encodeURIComponent(taskId)}/crit`, { method: "POST" });
}

// getDocRaw reads a doc's file as text.
export async function getDocRaw(id: string, signal?: AbortSignal): Promise<string> {
  const resp = await fetch(`/api/docs/${encodeURIComponent(id)}/raw`, { signal });
  const body = await resp.text();
  if (resp.ok) return body;
  let message = body.trim() || resp.statusText;
  try {
    message = (JSON.parse(body) as { message?: string }).message ?? message;
  } catch {
    // Not JSON; keep the text.
  }
  throw new ApiError(resp.status, "error", message);
}

export function switchAgent(taskId: string, role: Role, harness: string, model: string): Promise<unknown> {
  return call(`/api/tasks/${encodeURIComponent(taskId)}/actions/agent`, {
    method: "POST",
    body: JSON.stringify({ role, harness, model }),
  });
}

// resumeTask lifts a paused ticket's pause; its agent reads the note first.
export function resumeTask(taskId: string, note: string): Promise<unknown> {
  return call(`/api/tasks/${encodeURIComponent(taskId)}/actions/resume`, { method: "POST", body: JSON.stringify({ note }) });
}

// planLooked records that the plan page showed Ben the snapshot at seq.
export function planLooked(taskId: string, seq: number): Promise<unknown> {
  return call(`/api/plans/${encodeURIComponent(taskId)}/looked`, { method: "POST", body: JSON.stringify({ seq }) });
}

// setPlanAuto turns a plan's auto mode on or off.
export function setPlanAuto(taskId: string, on: boolean): Promise<unknown> {
  return call(`/api/tasks/${encodeURIComponent(taskId)}/plan/auto`, { method: "POST", body: JSON.stringify({ on }) });
}

export function restartTask(taskId: string): Promise<unknown> {
  return call(`/api/tasks/${encodeURIComponent(taskId)}/actions/restart`, { method: "POST" });
}

export function getBastion(signal?: AbortSignal): Promise<BastionStatus> {
  return call<BastionStatus>("/api/bastion", { signal });
}

export function bastionAction(action: "start" | "stop" | "decline"): Promise<BastionStatus> {
  return call<BastionStatus>(`/api/bastion/${action}`, { method: "POST", body: "{}" });
}

export function enterPIN(pin: string): Promise<BastionStatus> {
  return call<BastionStatus>("/api/bastion/pin", { method: "POST", body: JSON.stringify({ pin }) });
}

export function listRuns(signal?: AbortSignal): Promise<RunStatus[]> {
  return call<RunStatus[]>("/api/runs", { signal });
}

export function getRun(id: string, signal?: AbortSignal): Promise<RunStatus> {
  return call<RunStatus>(`/api/runs/${encodeURIComponent(id)}`, { signal });
}

export function getTaskRuns(taskId: string, signal?: AbortSignal): Promise<RunStatus[]> {
  return call<RunStatus[]>(`/api/tasks/${encodeURIComponent(taskId)}/runs`, { signal });
}

// approveRun sends the digest of the run as the page showed it, and the steps
// Ben selected; the rest never run. hopper up refuses it if the run would now
// compose or resolve to anything else.
export function approveRun(id: string, digest: string, steps: number[]): Promise<RunStatus> {
  return call<RunStatus>(`/api/runs/${encodeURIComponent(id)}/approve`, {
    method: "POST",
    body: JSON.stringify({ digest, steps }),
  });
}

export interface GrantScope {
  site: string;
  tool: string;
  account?: string;
  context?: string;
  namespace?: string;
  verbs: string[];
  kinds?: string[];
  selectors?: boolean;
}

export interface GrantAsked {
  scope: GrantScope;
  duration: string;
  max_runs?: number;
  reason: string;
}

// GrantRequest is a grant an agent asked for. words is its scope in plain
// words; a request with a problem can only be denied.
export interface GrantRequest {
  id: string;
  task_id: string;
  created_at: string;
  asked: GrantAsked;
  words: string;
  // The asked duration in minutes, as hopper up reads it.
  minutes?: number;
  digest?: string;
  problem?: string;
}

// Grant is a grant in force on this laptop.
export interface Grant {
  id: string;
  request_id: string;
  task_id: string;
  asked: GrantAsked;
  expires_at: string;
  max_runs: number;
  used: number;
  words: string;
}

export interface GrantsView {
  requests: GrantRequest[];
  live: Grant[];
}

export function getGrants(signal?: AbortSignal): Promise<GrantsView> {
  return call<GrantsView>("/api/grants", { signal });
}

// approveGrant approves a grant as the card showed it, for a duration and
// run cap that may only be lower than asked.
export function approveGrant(id: string, digest: string, duration: string, maxRuns: number): Promise<Grant> {
  return call<Grant>(`/api/grants/requests/${encodeURIComponent(id)}/approve`, {
    method: "POST",
    body: JSON.stringify({ digest, duration, max_runs: maxRuns }),
  });
}

export function denyGrant(id: string, reason: string): Promise<void> {
  return call<void>(`/api/grants/requests/${encodeURIComponent(id)}/deny`, { method: "POST", body: JSON.stringify({ reason }) });
}

export function revokeGrant(id: string): Promise<Grant> {
  return call<Grant>(`/api/grants/${encodeURIComponent(id)}/revoke`, { method: "POST" });
}

export function denyRun(id: string, reason: string): Promise<RunStatus> {
  return call<RunStatus>(`/api/runs/${encodeURIComponent(id)}/deny`, {
    method: "POST",
    body: JSON.stringify({ reason }),
  });
}

export interface StepEnd {
  state: StepState;
  exit_code?: number;
  started_at?: string;
  ended_at?: string;
}

export interface OutputHandlers {
  // reset is called when the stream (re)opens: it sends the output from the start.
  reset: () => void;
  output: (text: string, skipped: number) => void;
  state: (s: StepEnd) => void;
}

// streamOutput follows one step's output until the step ends.
export function streamOutput(runId: string, step: number, h: OutputHandlers): () => void {
  const source = new EventSource(`/api/runs/${encodeURIComponent(runId)}/steps/${step}/output`);
  source.onopen = h.reset;
  source.addEventListener("output", (e) => {
    const o = JSON.parse((e as MessageEvent).data) as { text: string; skipped?: number };
    h.output(o.text, o.skipped ?? 0);
  });
  source.addEventListener("state", (e) => {
    const s = JSON.parse((e as MessageEvent).data) as StepEnd;
    h.state(s);
    if (finalState(s.state)) source.close();
  });
  return () => source.close();
}

export function confirmSwitch(tailnet: string): Promise<TailnetView> {
  return call<TailnetView>("/api/tailnet/switch", { method: "POST", body: JSON.stringify({ tailnet }) });
}

export function setSwitchMode(mode: SwitchMode): Promise<TailnetView> {
  return call<TailnetView>("/api/tailnet/mode", { method: "POST", body: JSON.stringify({ mode }) });
}

export function releaseHeld(): Promise<TailnetView> {
  return call<TailnetView>("/api/tailnet/release-held", { method: "POST" });
}

// PageLink is whether the page reaches hopper up: down while it restarts,
// refused when it no longer takes this page's cookie.
export type PageLink = "live" | "down" | "refused";

export interface StreamHandlers {
  open: () => void;
  closed: (why: PageLink) => void;
  link: (l: Link) => void;
  change: (c: Change) => void;
  bastion: (b: BastionStatus) => void;
  runs: () => void;
  tailnet: (t: TailnetView) => void;
  runGrants: () => void;
  update: (u: PageUpdate) => void;
}

// PageUpdate is a daemon build this hopper up has not caught up with: about
// to update itself, waiting for a run to end first, or, with error, unable
// to. Empty once it has caught up.
export interface PageUpdate {
  version?: string;
  commit?: string;
  error?: string;
  waiting?: boolean;
}

const firstRetry = 1000;
const maxRetry = 10_000;

// subscribe follows the event stream across restarts of hopper up. The browser
// retries a dropped stream by itself, but gives up on one that comes back
// with an error status (hopper up starting, or refusing the cookie), so that
// one is opened again here.
export function subscribe(h: StreamHandlers): () => void {
  let source: EventSource | null = null;
  let timer: number | undefined;
  let delay = firstRetry;
  let stopped = false;

  const retry = async () => {
    const refused = await fetch("/api/tailnet").then(
      (r) => r.status === 401,
      () => false,
    );
    if (stopped) return;
    h.closed(refused ? "refused" : "down");
    timer = window.setTimeout(connect, delay);
    delay = Math.min(delay * 2, maxRetry);
  };
  const connect = () => {
    const s = new EventSource("/api/events");
    source = s;
    s.onopen = () => {
      delay = firstRetry;
      h.open();
    };
    s.onerror = () => {
      if (s.readyState !== EventSource.CLOSED) {
        h.closed("down");
        return;
      }
      s.close();
      void retry();
    };
    s.addEventListener("link", (e) => h.link(JSON.parse((e as MessageEvent).data)));
    s.addEventListener("change", (e) => h.change(JSON.parse((e as MessageEvent).data)));
    s.addEventListener("bastion", (e) => h.bastion(JSON.parse((e as MessageEvent).data)));
    s.addEventListener("runs", h.runs);
    s.addEventListener("run_grants", h.runGrants);
    s.addEventListener("tailnet", (e) => h.tailnet(JSON.parse((e as MessageEvent).data)));
    s.addEventListener("update", (e) => h.update(JSON.parse((e as MessageEvent).data)));
  };
  connect();
  return () => {
    stopped = true;
    clearTimeout(timer);
    source?.close();
  };
}
