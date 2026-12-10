// A question the daemon raised with an action is answered by an option only:
// the daemon acts on the option, and refuses text.

interface Answerable {
  options: string[];
  action?: string;
}

export function takesText(q: Answerable): boolean {
  return !q.action;
}
