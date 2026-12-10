import { FileDiff, FileImage, FileText } from "lucide-react";
import { Link } from "react-router";
import type { Doc, Thread } from "~/api/client";
import { draftCount } from "~/components/requests/reviewing";

const icons = { diff: FileDiff, image: FileImage, markdown: FileText };

// DocList is every doc the task has, newest first, each opening in the middle
// pane: the docs an agent showed, and a diff snapshot per round.
export function DocList({ taskId, docs, threads }: { taskId: string; docs: Doc[]; threads: Thread[] }) {
  if (docs.length === 0) return null;
  const shown = [...docs].sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at));
  return (
    <div className="mt-4">
      <h3 className="mb-1.5 text-[12px] text-muted-foreground">Docs</h3>
      <ul className="grid gap-1 text-[13px]">
        {shown.map((d) => {
          const Icon = icons[d.kind] ?? FileText;
          const on = threads.filter((t) => t.doc_id === d.id);
          const drafts = draftCount(on);
          return (
            <li key={d.id} className="flex min-w-0 items-baseline gap-2">
              <Icon className="relative top-[2px] size-3.5 shrink-0 text-gray-400" strokeWidth={1.5} />
              <Link
                to={`/tasks/${encodeURIComponent(taskId)}/docs/${encodeURIComponent(d.id)}`}
                className="truncate text-blue-600 underline-offset-2 hover:underline dark:text-blue-300"
              >
                {d.title || d.id}
              </Link>
              <span className="shrink-0 text-[12px] text-muted-foreground">
                {d.round > 0 && `round ${d.round}`}
                {on.length > 0 && `${d.round > 0 ? " · " : ""}${on.length} thread${on.length === 1 ? "" : "s"}`}
                {drafts > 0 && `, ${drafts} draft${drafts === 1 ? "" : "s"}`}
              </span>
            </li>
          );
        })}
      </ul>
    </div>
  );
}
