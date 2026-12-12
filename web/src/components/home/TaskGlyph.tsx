import { CircleCheck, CircleDashed, CircleDot, CircleSlash, Eye, GitMerge, GitPullRequest, ListTree, type LucideIcon, MessageCircle } from "lucide-react";
import { cn } from "@/lib/utils";
import type { Row } from "~/api/client";
import { type StatusGlyph, statusIcon } from "~/components/task/stage";

const glyphs: Record<StatusGlyph, LucideIcon> = {
  chat: MessageCircle,
  plan: ListTree,
  queued: CircleDashed,
  coding: CircleDot,
  review: Eye,
  pr: GitPullRequest,
  merged: GitMerge,
  landed: CircleCheck,
  closed: CircleSlash,
};

const glyphTones = {
  plain: "text-muted-foreground",
  good: "text-seafoam-600 dark:text-seafoam-300",
  warn: "text-yellow-600 dark:text-yellow-300",
  bad: "text-red-600 dark:text-red-300",
};

// TaskGlyph is the icon for where a task stands, as the queue showed it.
export function TaskGlyph({ row, now }: { row: Row; now: number }) {
  const icon = statusIcon(row, now);
  const Glyph = glyphs[icon.glyph];
  return (
    <span title={icon.label || undefined} className="inline-flex shrink-0">
      <Glyph aria-label={icon.label} className={cn("size-3.5", glyphTones[icon.tone])} />
    </span>
  );
}

// PlanGlyph is a plan's icon.
export function PlanGlyph({ className }: { className?: string }) {
  return <ListTree aria-label="plan" className={cn("size-3.5 shrink-0 text-muted-foreground", className)} />;
}
