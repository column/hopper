import type { Brief as BriefShape } from "../api";

function Items({ label, items }: { label: string; items: string[] | null }) {
  if (!items || items.length === 0) return null;
  return (
    <section className="brief-list">
      <h3>{label}</h3>
      <ul>
        {items.map((item, i) => (
          <li key={i}>{item}</li>
        ))}
      </ul>
    </section>
  );
}

export function Brief({ brief }: { brief: BriefShape | null }) {
  if (!brief || (!brief.goal && !brief.status)) {
    return <p className="empty">No brief yet.</p>;
  }
  return (
    <div className="brief">
      {brief.stale && <p className="stale">Stale: the last turn ended without updating the brief.</p>}
      {brief.goal && <p className="goal">{brief.goal}</p>}
      {brief.status && <p className="status">{brief.status}</p>}
      <Items label="Next" items={brief.next} />
      <Items label="Done" items={brief.done} />
      <Items label="Decided" items={brief.decided} />
    </div>
  );
}
