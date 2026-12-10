import { useEffect, useState } from "react";
import { Link, useNavigate } from "react-router";
import { Kbd } from "@/components/ui/kbd";
import { type CritReview, openCrit, type Row, type TaskDetail } from "~/api/client";
import { ErrorText } from "~/components/requests/common";
import { diffDoc } from "~/components/requests/reviewing";
import { useKeys } from "~/lib/keys";

interface Props {
  row: Row;
  detail: TaskDetail | null;
}

// CritView is the task's review in Crit, right of the queue. Crit runs on the
// box and hopper up forwards it here. Ben's comments and Finish Review answer
// the review card, so the view closes once the card does.
export function CritView({ row, detail }: Props) {
  const navigate = useNavigate();
  const brief = `/tasks/${encodeURIComponent(row.id)}`;
  const [review, setReview] = useState<CritReview | null>(null);
  const [error, setError] = useState<string | null>(null);
  const diff = diffDoc([], detail?.docs ?? []);

  useEffect(() => {
    let live = true;
    openCrit(row.id).then(
      (r) => live && setReview(r),
      (e: unknown) => live && setError(e instanceof Error ? e.message : String(e)),
    );
    return () => {
      live = false;
    };
  }, [row.id]);

  const cardOpen = !review || row.requests.some((q) => q.id === review.card);
  useEffect(() => {
    if (!cardOpen) navigate(brief, { replace: true });
  }, [cardOpen, brief]);

  useKeys((e) => {
    if (e.key !== "Escape") return false;
    navigate(brief);
    return true;
  }, true);

  return (
    <div className="flex h-full min-h-0 flex-col">
      <p className="flex items-baseline gap-3 border-b px-4 py-2 text-[12px] text-muted-foreground">
        <Link to={brief} className="text-blue-600 hover:underline dark:text-blue-300">
          ← Close review
        </Link>
        <Kbd className="-ml-2">esc</Kbd>
        <span className="min-w-0 truncate">
          Crit · {row.ticket ? `${row.ticket} · ` : ""}
          {row.title}
        </span>
        <span className="hidden lg:inline">Finish Review sends your comments to the coder; none approves</span>
        {diff && (
          <a className="ml-auto text-blue-600 hover:underline dark:text-blue-300" href={`/api/docs/${encodeURIComponent(diff)}/raw`} target="_blank" rel="noreferrer">
            Raw
          </a>
        )}
      </p>
      {error && <ErrorText className="m-4">{error}</ErrorText>}
      {!error && !review && <p className="m-4 text-[13px] text-muted-foreground">Starting Crit on the box…</p>}
      {review && <iframe title="Crit review" src={review.url} className="min-h-0 w-full flex-1 border-0 bg-white" />}
    </div>
  );
}
