import { ExternalLink, GitPullRequest } from "lucide-react";
import type { TaskLink } from "~/api/client";

// Links are what the task's agents linked, such as a dev server or an
// artifact, after the task's PR. Each opens in a new tab on this machine.
export function Links({ links }: { links: TaskLink[] }) {
  if (links.length === 0) return null;
  return (
    <div className="mt-4">
      <h3 className="mb-1.5 text-[12px] text-muted-foreground">Links</h3>
      <ul className="grid gap-1 text-[13px]">
        {links.map((l) => {
          const Icon = l.source === "pr" ? GitPullRequest : ExternalLink;
          return (
            <li key={l.url} className="flex min-w-0 gap-2">
              <Icon className="mt-[3px] size-3.5 shrink-0 text-gray-400" strokeWidth={1.5} />
              <a
                href={l.url}
                title={l.url}
                target="_blank"
                rel="noreferrer"
                className="truncate text-blue-600 underline-offset-2 hover:underline dark:text-blue-300"
              >
                {l.text}
              </a>
            </li>
          );
        })}
      </ul>
    </div>
  );
}
