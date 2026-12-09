import { useEffect, useRef } from "react";
import type { Row } from "../api";
import { isDown, isUp, useKeys } from "../keys";
import { age } from "../time";

interface Props {
  rows: Row[];
  selectedId: string | null;
  now: number;
  onSelect: (id: string) => void;
  onOpen: (id: string) => void;
}

export function Queue({ rows, selectedId, now, onSelect, onOpen }: Props) {
  const index = rows.findIndex((r) => r.id === selectedId);
  const selected = useRef<HTMLLIElement>(null);

  useEffect(() => {
    selected.current?.scrollIntoView({ block: "nearest" });
  }, [selectedId]);

  useKeys((e) => {
    if (rows.length === 0) return false;
    if (isDown(e)) {
      onSelect(rows[Math.min(index + 1, rows.length - 1)].id);
      return true;
    }
    if (isUp(e)) {
      onSelect(rows[Math.max(index - 1, 0)].id);
      return true;
    }
    if (e.key === "Enter" && index >= 0) {
      onOpen(rows[index].id);
      return true;
    }
    return false;
  });

  if (rows.length === 0) {
    return <p className="empty">Nothing open.</p>;
  }
  return (
    <ul className="queue" role="listbox" aria-label="Tasks">
      {rows.map((r) => {
        const isSelected = r.id === selectedId;
        return (
          <li
            key={r.id}
            ref={isSelected ? selected : undefined}
            role="option"
            aria-selected={isSelected}
            className={`row state-${r.state.replace(" ", "-")}${isSelected ? " selected" : ""}`}
            onClick={() => onOpen(r.id)}
          >
            <span className="row-title">{r.title}</span>
            <span className="row-state">{r.state}</span>
            <span className="row-reason">{r.reason}</span>
            <span className="row-age">{age(r.since, now)}</span>
          </li>
        );
      })}
    </ul>
  );
}
