// modelOptions are the models a switch offers on a harness: "" for its
// default, then the ones it lists, then the agent's own when the list lacks
// it. Null when the harness lists none, so the model is typed.
export function modelOptions(listed: string[] | undefined, current: string): string[] | null {
  if (!listed?.length) return null;
  const options = ["", ...listed];
  if (current && !listed.includes(current)) options.push(current);
  return options;
}
