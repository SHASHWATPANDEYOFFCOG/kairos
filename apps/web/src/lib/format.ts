import type { JobState } from "./types";

export function shortId(id?: string, n = 8): string {
  if (!id) return "—";
  return id.length > n ? id.slice(-n) : id;
}

export function num(v?: string | number | null): number {
  if (v === undefined || v === null || v === "") return 0;
  const n = typeof v === "number" ? v : Number(v);
  return Number.isFinite(n) ? n : 0;
}

export function fmtInt(v?: string | number | null): string {
  return num(v).toLocaleString("en-US");
}

export function fmtRate(v?: number): string {
  const n = v ?? 0;
  return n >= 100 ? n.toFixed(0) : n >= 10 ? n.toFixed(1) : n.toFixed(2);
}

export function fmtPct(v?: number): string {
  return `${((v ?? 0) * 100).toFixed(1)}%`;
}

// Parses a proto3 JSON Duration ("12.5s") into seconds.
export function durationSeconds(d?: string): number {
  if (!d) return 0;
  const n = parseFloat(d);
  return Number.isFinite(n) ? n : 0;
}

export function fmtSeconds(s: number): string {
  if (s < 1) return `${Math.round(s * 1000)} ms`;
  if (s < 9.95) return `${s.toFixed(1)} s`;
  // Round once, then split, so 59.6 s reads "1m 0s" and never "60s".
  const t = Math.round(s);
  if (t < 60) return `${t} s`;
  if (t < 3600) return `${Math.floor(t / 60)}m ${t % 60}s`;
  const m = Math.round(t / 60);
  if (m < 1440) return `${Math.floor(m / 60)}h ${m % 60}m`;
  const h = Math.round(t / 3600);
  return `${Math.floor(h / 24)}d ${h % 24}h`;
}

export function ago(ts?: string, now = Date.now()): string {
  if (!ts) return "—";
  const d = (now - new Date(ts).getTime()) / 1000;
  if (Math.abs(d) < 1) return "now";
  return d >= 0 ? `${fmtSeconds(d)} ago` : `in ${fmtSeconds(-d)}`;
}

export function fmtTime(ts?: string, zone?: string): string {
  if (!ts) return "—";
  try {
    return new Date(ts).toLocaleString("en-GB", {
      timeZone: zone,
      year: "numeric",
      month: "short",
      day: "2-digit",
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
      hour12: false,
    });
  } catch {
    // An unknown IANA zone (still being typed, say) falls back to UTC.
    return new Date(ts).toISOString().replace("T", " ").slice(0, 19) + " UTC";
  }
}

export const STATES: JobState[] = [
  "JOB_STATE_BLOCKED",
  "JOB_STATE_SCHEDULED",
  "JOB_STATE_READY",
  "JOB_STATE_LEASED",
  "JOB_STATE_SUCCEEDED",
  "JOB_STATE_SKIPPED",
  "JOB_STATE_DEAD",
  "JOB_STATE_CANCELLED",
];

export function stateName(s?: string): string {
  return (s ?? "JOB_STATE_UNSPECIFIED").replace("JOB_STATE_", "").toLowerCase();
}

export function stateEnum(s: string): JobState {
  return `JOB_STATE_${s.toUpperCase()}` as JobState;
}

export const TERMINAL = new Set(["succeeded", "skipped", "dead", "cancelled"]);

// plainSnippet turns a Markdown search snippet into readable plain text:
// code fences, emphasis and inline-code markers go, list dashes become bullets.
export function plainSnippet(s: string): string {
  return s
    .replace(/```[a-z]*\s*/gi, "")
    .replace(/\*\*|__|`/g, "")
    .replace(/(^|\s)- (?=\S)/g, "$1• ")
    .replace(/\s{2,}/g, " ")
    .trim();
}
