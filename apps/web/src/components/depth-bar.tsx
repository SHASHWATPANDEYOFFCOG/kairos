import { fmtInt, num } from "@/lib/format";
import { STATE_COLOR } from "./state-badge";

const ORDER = ["blocked", "scheduled", "ready", "leased", "succeeded", "skipped", "dead", "cancelled"];

// StackedDepthBar: one row, segments per job state with 2 px gaps, legend
// with counts underneath so colour never carries the meaning alone.
export function StackedDepthBar({ depth, compact }: { depth?: Record<string, string>; compact?: boolean }) {
  const entries = ORDER.map((s) => [s, num(depth?.[s])] as const).filter(([, n]) => n > 0);
  const total = entries.reduce((a, [, n]) => a + n, 0);
  if (total === 0) {
    return <div className="h-2 rounded-full bg-raised" aria-label="No jobs" />;
  }
  return (
    <div>
      <div className="flex h-2 gap-[2px] overflow-hidden rounded-full" role="img" aria-label={entries.map(([s, n]) => `${s} ${n}`).join(", ")}>
        {entries.map(([s, n]) => (
          <div
            key={s}
            className={s === "skipped" ? "hatch" : undefined}
            style={{ width: `${(n / total) * 100}%`, backgroundColor: STATE_COLOR[s], minWidth: 3 }}
            title={`${s}: ${n}`}
          />
        ))}
      </div>
      {!compact && (
        <ul className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-xs text-ink-2">
          {entries.map(([s, n]) => (
            <li key={s} className="inline-flex items-center gap-1.5">
              <span className="size-2 rounded-sm" style={{ backgroundColor: STATE_COLOR[s] }} aria-hidden />
              {s} <span className="tabular text-ink">{fmtInt(n)}</span>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
