import { AppWindow, ExternalLink, GitPullRequest } from "lucide-react";
import { Kbd } from "@/components/ui/kbd";
import type { TaskLink } from "~/api/client";
import { useKeys } from "~/lib/keys";
import { RemoveButton, useTaskEdit } from "~/review/hide";

// appLinks are the servers the task's agents linked on the box, such as a dev
// server. hopper up forwards each to a laptop port when it is opened.
export function appLinks(links: TaskLink[] | undefined): TaskLink[] {
  return (links ?? []).filter((l) => !!l.box_port);
}

// linkHref is where a link opens: a box link goes through hopper up, which
// forwards a laptop port to it and sends the tab there.
export function linkHref(taskId: string, l: TaskLink): string {
  if (!l.box_port) return l.url;
  return `/api/tasks/${encodeURIComponent(taskId)}/open?${new URLSearchParams({ url: l.url })}`;
}

// Links are the task's app links, then its PR, then what else its agents
// linked, such as an artifact. Each opens in a new tab; o opens the first app
// unless a card has o for itself (oKey false). Each but the PR can be removed.
export function Links({ taskId, links, oKey = true, className = "mt-4" }: { taskId: string; links: TaskLink[]; oKey?: boolean; className?: string }) {
  const apps = appLinks(links);
  const edit = useTaskEdit(taskId);
  useKeys((e) => {
    if (!oKey || e.key !== "o" || apps.length === 0) return false;
    window.open(linkHref(taskId, apps[0]), "_blank", "noopener,noreferrer");
    return true;
  });
  if (links.length === 0) return null;
  const ordered = [...apps, ...links.filter((l) => !l.box_port)];
  return (
    <div className={className}>
      <h3 className="mb-1.5 text-meta text-muted-foreground">Links</h3>
      <ul className="grid gap-1 text-note">
        {ordered.map((l) => {
          const Icon = l.box_port ? AppWindow : l.source === "pr" ? GitPullRequest : ExternalLink;
          return (
            <li key={l.url} className="group flex min-w-0 items-center gap-2">
              <Icon className="size-3.5 shrink-0 text-gray-400" strokeWidth={1.5} />
              <LinkAnchor taskId={taskId} link={l} />
              {oKey && l === apps[0] && <Kbd className="ml-auto">o</Kbd>}
              {l.source !== "pr" && (
                <RemoveButton label={`Remove ${l.text}`} onClick={() => void edit.unlink(l.url)} className={oKey && l === apps[0] ? "" : "ml-auto"} />
              )}
            </li>
          );
        })}
      </ul>
      {edit.error && <p className="mt-1 text-meta text-red-600">{edit.error}</p>}
    </div>
  );
}

// AppLinks heads a review card: the app to try before reading the diff.
export function AppLinks({ taskId, links }: { taskId: string; links: TaskLink[] | undefined }) {
  const apps = appLinks(links);
  if (apps.length === 0) return null;
  return (
    <div className="mt-3 rounded-md border bg-gray-25 px-2.5 py-2 text-note dark:bg-white/[0.02]">
      <p className="mb-1 text-meta text-muted-foreground">Open the app</p>
      <ul className="grid gap-1">
        {apps.map((l, i) => (
          <li key={l.url} className="flex min-w-0 items-center gap-2">
            <AppWindow className="size-3.5 shrink-0 text-gray-400" strokeWidth={1.5} />
            <LinkAnchor taskId={taskId} link={l} />
            {i === 0 && <Kbd className="ml-auto">o</Kbd>}
          </li>
        ))}
      </ul>
    </div>
  );
}

function LinkAnchor({ taskId, link }: { taskId: string; link: TaskLink }) {
  return (
    <a
      href={linkHref(taskId, link)}
      title={link.box_port ? `${link.url} on the box` : link.url}
      target="_blank"
      rel="noreferrer"
      className="truncate text-blue-600 underline-offset-2 hover:underline dark:text-blue-300"
    >
      {link.text}
    </a>
  );
}
