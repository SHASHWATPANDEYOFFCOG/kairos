"use client";

// Fourteen daily bars, oldest first. One series, one hue; the exact count is
// in each bar's tooltip and the total sits beside the chart as text.
export function DailyBars({ counts, label }: { counts: number[]; label: string }) {
  const max = Math.max(1, ...counts);
  const today = new Date();
  return (
    <div className="flex h-8 items-end gap-[2px]" role="img" aria-label={label}>
      {counts.map((c, i) => {
        const d = new Date(today);
        d.setUTCDate(today.getUTCDate() - (counts.length - 1 - i));
        const day = d.toISOString().slice(5, 10);
        return (
          <div key={i} className="group relative flex h-full w-2 items-end">
            <div
              className="w-full rounded-t-[2px]"
              style={{
                height: c === 0 ? "2px" : `${Math.max(12, (c / max) * 100)}%`,
                background: c === 0 ? "var(--color-line-strong)" : "var(--color-ai)",
              }}
            />
            <span className="pointer-events-none absolute bottom-full left-1/2 z-10 mb-1 hidden -translate-x-1/2 whitespace-nowrap rounded bg-raised px-1.5 py-0.5 font-mono text-[10px] text-ink shadow group-hover:block">
              {day}: {c}
            </span>
          </div>
        );
      })}
    </div>
  );
}
