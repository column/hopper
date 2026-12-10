import { Check, Circle } from "lucide-react";
import type { Brief as BriefShape } from "~/api/client";

const ITEM = "flex gap-2 [overflow-wrap:anywhere]";
const ICON = "mt-[3px] size-3.5 shrink-0 text-gray-400";

function Text({ title, children }: { title: string; children: string }) {
  if (!children) return null;
  return (
    <div className="mt-4 first:mt-0">
      <h3 className="mb-1 text-[12px] text-muted-foreground">{title}</h3>
      <p className="text-[14px] whitespace-pre-wrap [overflow-wrap:anywhere]">{children}</p>
    </div>
  );
}

function Todo({ items }: { items: string[] }) {
  if (items.length === 0) return null;
  return (
    <div className="mt-4">
      <h3 className="mb-1.5 text-[12px] text-muted-foreground">Todo</h3>
      <ul className="grid gap-1 text-[13px]">
        {items.map((item, i) => (
          <li key={i} className={ITEM}>
            <Circle className={ICON} strokeWidth={1.5} />
            {item}
          </li>
        ))}
      </ul>
    </div>
  );
}

function Done({ items }: { items: string[] }) {
  if (items.length === 0) return null;
  return (
    <details className="group/fold mt-4 text-[13px]">
      <summary className="inline-flex cursor-pointer list-none items-center gap-1.5 text-[12px] text-muted-foreground hover:text-foreground [&::-webkit-details-marker]:hidden">
        <span className="inline-block w-2 transition-transform group-open/fold:rotate-90">›</span>
        Done
        <span className="rounded bg-gray-100 px-1.5 text-[11px] leading-[18px] text-gray-600 dark:bg-white/[0.08] dark:text-gray-300">
          {items.length}
        </span>
      </summary>
      <ul className="mt-1.5 grid gap-1 text-muted-foreground">
        {items.map((item, i) => (
          <li key={i} className={ITEM}>
            <Check className={ICON} />
            {item}
          </li>
        ))}
      </ul>
    </details>
  );
}

// Brief is where the task stands, what is left, and, folded, what is done.
// shown holds text a card already shows; the brief leaves out a status that
// is a card's summary, but keeps every todo item, since a review's next step
// is in the action bar only while that card is active.
export function Brief({ brief, shown }: { brief: BriefShape | null; shown: Set<string> }) {
  if (!brief || (!brief.goal && !brief.status)) return null;
  return (
    <div>
      {brief.stale && <p className="mb-2 text-[13px] text-yellow-700 dark:text-yellow-500">Brief not updated last turn</p>}
      <Text title="Goal">{brief.goal}</Text>
      {!shown.has(brief.status) && <Text title="Status">{brief.status}</Text>}
      <Todo items={brief.todo ?? []} />
      <Done items={brief.done ?? []} />
    </div>
  );
}
