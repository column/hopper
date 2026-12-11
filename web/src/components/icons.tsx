import { CircleAlert, CircleCheck, CircleDashed, CircleX, CircleDot, CircleHelp, Eye, GitMerge, KeyRound, type LucideIcon, SquareTerminal, TriangleAlert, Users } from "lucide-react";
import { cn } from "@/lib/utils";
import type { RequestType, State } from "~/api/client";

const STATE: Record<State, { icon: LucideIcon; tone: string }> = {
  "needs you": { icon: CircleAlert, tone: "text-orange-500 dark:text-orange-400" },
  working: { icon: CircleDot, tone: "text-blue-500 dark:text-blue-400" },
  waiting: { icon: CircleDashed, tone: "text-gray-400 dark:text-gray-500" },
};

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

export function StateIcon({ state, className }: { state: State; className?: string }) {
  const { icon: Icon, tone } = STATE[state] ?? STATE.waiting;
  return <Icon aria-label={state} className={cn("size-4 shrink-0", tone, className)} />;
}

export function TypeIcon({ type, className }: { type: RequestType; className?: string }) {
  const { icon: Icon, tone } = TYPE[type] ?? TYPE.question;
  return <Icon aria-label={type} className={cn("size-4 shrink-0", tone, className)} />;
}
