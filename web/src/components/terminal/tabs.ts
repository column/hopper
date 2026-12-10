// cycle is the id of the tab delta places from id, wrapping at either end.
// An id not among the tabs counts as the first.
export function cycle(tabs: readonly { id: string }[], id: string, delta: number): string {
  if (tabs.length === 0) return id;
  const i = Math.max(0, tabs.findIndex((t) => t.id === id));
  return tabs[(((i + delta) % tabs.length) + tabs.length) % tabs.length].id;
}
