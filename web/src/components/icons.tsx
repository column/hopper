import { CircleCheck, CircleX, CircleHelp, Eye, GitMerge, KeyRound, type LucideIcon, SquareTerminal, TriangleAlert, Users } from "lucide-react";
import { cn } from "@/lib/utils";
import type { RequestType } from "~/api/client";

const TYPE: Record<RequestType, { icon: LucideIcon; tone: string }> = {
  question: { icon: CircleHelp, tone: "text-blue-500 dark:text-blue-400" },
  review: { icon: Eye, tone: "text-purple-500 dark:text-purple-400" },
  run: { icon: SquareTerminal, tone: "text-orange-500 dark:text-orange-400" },
  reviewers: { icon: Users, tone: "text-purple-500 dark:text-purple-400" },
  merge: { icon: GitMerge, tone: "text-seafoam-700 dark:text-seafoam-500" },
  close: { icon: CircleCheck, tone: "text-seafoam-700 dark:text-seafoam-500" },
  done: { icon: CircleCheck, tone: "text-green-600 dark:text-green-500" },
  error: { icon: TriangleAlert, tone: "text-red-500 dark:text-red-400" },
  problem: { icon: CircleX, tone: "text-red-600 dark:text-red-400" },
  run_grant: { icon: KeyRound, tone: "text-orange-500 dark:text-orange-400" },
};

export function TypeIcon({ type, className }: { type: RequestType; className?: string }) {
  const { icon: Icon, tone } = TYPE[type] ?? TYPE.question;
  return <Icon aria-label={type} className={cn("size-4 shrink-0", tone, className)} />;
}
