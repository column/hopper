import type { Parent, Promotion, Row } from "../api/client";

// The daemon's limits on a ticket's title and on Ben's text.
export const titleLimit = 200;
export const textLimit = 20000;

const newChatTitle = "New chat";

export function tracked(parents: Parent[]): Parent[] {
  return parents.filter((p) => !p.untracked_at);
}

export function parentLabel(p: Parent): string {
  return p.ticket ? `${p.ticket} · ${p.title}` : `${p.title} (project)`;
}

// firstParent is the parent a form starts on: the selected task's, if it is
// tracked, else the first tracked one.
export function firstParent(parents: Parent[], row: Row | null): string {
  const under = parents.find((p) => p.id === row?.parent_id);
  return (under ?? parents[0])?.id ?? "";
}

// promotion files the chat's issue under a parent issue by its ticket, or in
// a project by its title.
export function promotion(title: string, p: Parent): Promotion {
  return p.kind === "project" ? { title, project: p.title } : { title, parent: p.ticket };
}

// chatTitle is the title a promotion starts with: the chat's name, unless the
// agent never named it.
export function chatTitle(row: Row): string {
  return row.title === newChatTitle ? "" : row.title;
}

// fileBlocked says why the new-task form can't file yet, or "" when it can.
export function fileBlocked(title: string, parent: string, parentsError?: string): string {
  if (parentsError) return `Can't load the parents to file under: ${parentsError}`;
  if (parent === "") return "No tracked parent to file under. Track one: hopper parent track ENG-123";
  if (title.trim() === "") return "Write a title first";
  return "";
}
