import { stateName } from "@/lib/format";
import { cx } from "./ui";

// Fixed colour per job state, always paired with the state's name.
export const STATE_COLOR: Record<string, string> = {
  blocked: "#7f889a",
  scheduled: "#9887ef",
  ready: "#338ced",
  leased: "#d28e05",
  succeeded: "#0aac23",
  skipped: "#7f889a",
  dead: "#dc3c3d",
  cancelled: "#5d6577",
};

export function StateBadge({ state, className }: { state?: string; className?: string }) {
  const name = stateName(state);
  const color = STATE_COLOR[name] ?? "#7f889a";
  return (
    <span
      className={cx(
        "inline-flex items-center gap-1.5 rounded-full border px-2 py-0.5 text-xs font-medium text-ink",
        name === "skipped" && "hatch",
        className,
      )}
      style={{ borderColor: `${color}66`, backgroundColor: `${color}1f` }}
    >
      <span className="size-1.5 rounded-full" style={{ backgroundColor: color }} aria-hidden />
      {name}
    </span>
  );
}

const RUN_COLOR: Record<string, string> = {
  running: "#338ced",
  succeeded: "#0aac23",
  failed: "#dc3c3d",
  cancelled: "#5d6577",
};

export function RunStateBadge({ state }: { state?: string }) {
  const s = state ?? "unknown";
  const color = RUN_COLOR[s] ?? "#7f889a";
  return (
    <span
      className="inline-flex items-center gap-1.5 rounded-full border px-2 py-0.5 text-xs font-medium text-ink"
      style={{ borderColor: `${color}66`, backgroundColor: `${color}1f` }}
    >
      <span className="size-1.5 rounded-full" style={{ backgroundColor: color }} aria-hidden />
      {s}
    </span>
  );
}
