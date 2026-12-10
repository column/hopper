import { ChevronLeft, ChevronRight, X } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { Link } from "react-router";
import { Kbd } from "@/components/ui/kbd";
import type { Doc, Thread } from "~/api/client";
import { useModalKeys } from "~/lib/keys";
import { isHidden, RemoveButton, useTaskEdit } from "~/review/hide";

const rawURL = (d: Doc) => `/api/docs/${encodeURIComponent(d.id)}/raw`;

// Gallery is the task's images, oldest first, such as an agent's before and
// after screenshots. Clicking one opens it full size; a hidden one is listed
// under Hidden instead.
export function Gallery({ taskId, docs, threads }: { taskId: string; docs: Doc[]; threads: Thread[] }) {
  const [open, setOpen] = useState<number | null>(null);
  const edit = useTaskEdit(taskId);
  const images = docs.filter((d) => d.kind === "image" && !isHidden(d)).sort((a, b) => Date.parse(a.created_at) - Date.parse(b.created_at));
  if (images.length === 0) return null;
  return (
    <div className="mt-4">
      <h3 className="mb-1.5 text-[12px] text-muted-foreground">Images</h3>
      <ul className="grid grid-cols-[repeat(auto-fill,minmax(9rem,1fr))] gap-2">
        {images.map((d, i) => {
          const on = threads.filter((t) => t.doc_id === d.id).length;
          return (
            <li key={d.id} className="group min-w-0">
              <button
                type="button"
                onClick={() => setOpen(i)}
                className="block aspect-[16/10] w-full overflow-hidden rounded border bg-gray-50 hover:border-blue-400 focus-visible:outline-2 focus-visible:outline-blue-500 dark:bg-gray-900"
                aria-label={`Open ${d.title || d.id}`}
              >
                <img src={rawURL(d)} alt="" loading="lazy" className="size-full object-cover object-top" />
              </button>
              <div className="mt-0.5 flex min-w-0 items-center gap-1">
                <p className="min-w-0 flex-1 truncate text-[12px] text-muted-foreground" title={d.title}>
                  {d.title || d.id}
                  {on > 0 && ` · ${on} thread${on === 1 ? "" : "s"}`}
                </p>
                <RemoveButton label={`Hide ${d.title || d.id}`} onClick={() => void edit.hide(d.id)} />
              </div>
            </li>
          );
        })}
      </ul>
      {edit.error && <p className="mt-1 text-[12px] text-red-600">{edit.error}</p>}
      {open !== null && images[open] && (
        <Lightbox taskId={taskId} images={images} at={open} onMove={setOpen} onClose={() => setOpen(null)} />
      )}
    </div>
  );
}

interface LightboxProps {
  taskId: string;
  images: Doc[];
  at: number;
  onMove: (i: number) => void;
  onClose: () => void;
}

// Lightbox shows one image as large as the window allows. While it is open
// no shortcut behind it runs, and focus is inside it until it closes.
function Lightbox({ taskId, images, at, onMove, onClose }: LightboxProps) {
  const doc = images[at];
  const move = (by: number) => onMove((at + by + images.length) % images.length);
  const box = useRef<HTMLDivElement>(null);
  useModalKeys((e) => {
    if (e.key === "Escape") onClose();
    else if (e.key === "ArrowLeft" || e.key === "h") move(-1);
    else if (e.key === "ArrowRight" || e.key === "l") move(1);
    else return false;
    return true;
  });
  useEffect(() => {
    const opener = document.activeElement as HTMLElement | null;
    box.current?.focus();
    return () => opener?.focus();
  }, []);
  const trap = (e: React.KeyboardEvent) => {
    if (e.key !== "Tab" || !box.current) return;
    const stops = [...box.current.querySelectorAll<HTMLElement>("a[href], button")];
    if (stops.length === 0) return;
    const first = stops[0];
    const last = stops[stops.length - 1];
    if (e.shiftKey && (document.activeElement === first || document.activeElement === box.current)) {
      e.preventDefault();
      last.focus();
    } else if (!e.shiftKey && document.activeElement === last) {
      e.preventDefault();
      first.focus();
    }
  };

  return createPortal(
    <div
      role="dialog"
      aria-modal="true"
      aria-label={doc.title || doc.id}
      ref={box}
      tabIndex={-1}
      onKeyDown={trap}
      className="fixed inset-0 z-50 flex flex-col bg-black/90 text-white outline-none"
      onClick={(e) => e.target === e.currentTarget && onClose()}
    >
      <div className="flex items-center gap-3 bg-black px-4 py-2 text-[13px]">
        <span className="min-w-0 truncate font-medium">{doc.title || doc.id}</span>
        {images.length > 1 && (
          <span className="shrink-0 text-white/60">
            {at + 1} of {images.length}
          </span>
        )}
        <Link
          to={`/tasks/${encodeURIComponent(taskId)}/docs/${encodeURIComponent(doc.id)}`}
          className="ml-auto shrink-0 text-blue-300 hover:underline"
          onClick={onClose}
        >
          Comment
        </Link>
        <a href={rawURL(doc)} target="_blank" rel="noreferrer" className="shrink-0 text-blue-300 hover:underline">
          Actual size
        </a>
        <button type="button" onClick={onClose} className="flex shrink-0 items-center gap-1.5 text-white/80 hover:text-white" aria-label="Close">
          <Kbd className="bg-white/15 text-white">esc</Kbd>
          <X className="size-4" />
        </button>
      </div>
      <div className="flex min-h-0 flex-1 items-center justify-center gap-2 px-2 pb-4" onClick={(e) => e.target === e.currentTarget && onClose()}>
        {images.length > 1 && (
          <button type="button" onClick={() => move(-1)} className="shrink-0 rounded p-2 text-white/70 hover:bg-white/10 hover:text-white" aria-label="Previous image">
            <ChevronLeft className="size-6" />
          </button>
        )}
        <img key={doc.id} src={rawURL(doc)} alt={doc.title} className="max-h-full min-w-0 max-w-full object-contain" />
        {images.length > 1 && (
          <button type="button" onClick={() => move(1)} className="shrink-0 rounded p-2 text-white/70 hover:bg-white/10 hover:text-white" aria-label="Next image">
            <ChevronRight className="size-6" />
          </button>
        )}
      </div>
    </div>,
    document.body,
  );
}
