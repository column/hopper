import type { Resolved } from "../../api/client";

// target is where a step lands, in a few words: the aws account by name, or
// by ID when it has none; the kubectl cluster, then its namespace.
export function target(tool: string, r: Resolved): string {
  if (tool === "aws") return r.account_name || r.account_id || "";
  return [r.cluster || r.context, r.namespace].filter(Boolean).join(" / ");
}
