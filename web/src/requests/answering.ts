// A question the daemon raised with an action is answered by an option only:
// the daemon acts on the option, and refuses text.

interface Answerable {
  options: string[];
  action?: string;
}

export function takesText(q: Answerable): boolean {
  return !q.action;
}

export function questionHint(q: Answerable): string {
  const choose = `1–${q.options.length} choose`;
  return takesText(q) ? `${choose} · t write an answer` : choose;
}
