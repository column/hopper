import { cn } from "@/lib/utils";
import type { Row } from "~/api/client";
import { type ChipTone, stageChip } from "./stage";

const tones: Record<ChipTone, string> = {
  plain: "bg-gray-100 text-gray-600 dark:bg-white/[0.08] dark:text-gray-300",
  good: "bg-seafoam-50 text-seafoam-700 dark:bg-seafoam-500/15 dark:text-seafoam-300",
  warn: "bg-yellow-50 text-yellow-800 dark:bg-yellow-500/15 dark:text-yellow-300",
  bad: "bg-red-50 text-red-700 dark:bg-red-500/15 dark:text-red-300",
};

// StageChip is where the task is in its life; a PR's opens the PR on GitHub.
export function StageChip({ row, now, className }: { row: Row; now: number; className?: string }) {
  const chip = stageChip(row, now);
  if (!chip) return null;
  const style = cn("inline-flex max-w-full truncate rounded px-1.5 text-[11.5px] leading-[18px] font-medium", tones[chip.tone], className);
  if (!chip.href) return <span className={style}>{chip.label}</span>;
  return (
    <a
      href={chip.href}
      target="_blank"
      rel="noreferrer"
      title="Open the PR on GitHub"
      className={cn(style, "hover:underline")}
      onClick={(e) => e.stopPropagation()}
    >
      {chip.label}
    </a>
  );
}
