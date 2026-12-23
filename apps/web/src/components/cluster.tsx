"use client";

import { Server } from "lucide-react";
import { useState } from "react";
import { ago, fmtInt, num } from "@/lib/format";
import { useNow } from "@/lib/hooks";
import type { ClusterNode, Partition } from "@/lib/types";
import { cx, Table, Td, Th } from "./ui";

const NODE_COLORS = ["#338ced", "#e76624", "#00a888", "#d28e05", "#e24d8b", "#0aac23", "#9887ef", "#eb6263"];

// Colour follows the node, not its rank: assignment is by sorted node id so a
// node keeps its colour while others join or leave.
export function nodeColors(nodes: ClusterNode[]): Map<string, string> {
  const ids = [...nodes.map((n) => n.id)].sort();
  return new Map(ids.map((id, i) => [id, NODE_COLORS[i % NODE_COLORS.length]]));
}

export function KpiCard({ label, value, hint, tone }: { label: string; value: React.ReactNode; hint?: string; tone?: "warning" | "critical" }) {
  return (
    <div className="rounded-[var(--radius-card)] border border-line bg-surface px-4 py-3.5">
      <p className="text-xs text-ink-3">{label}</p>
      <p
        className={cx(
          "tabular mt-1 text-2xl font-semibold tracking-tight",
          tone === "critical" ? "text-critical-ink" : tone === "warning" ? "text-warning" : "text-ink",
        )}
      >
        {value}
      </p>
      {hint && <p className="mt-0.5 text-xs text-ink-3">{hint}</p>}
    </div>
  );
}

export function NodeCard({ node, color }: { node: ClusterNode; color: string }) {
  return (
    <div className="rounded-[var(--radius-card)] border border-line bg-surface p-4">
      <div className="flex items-start justify-between gap-3">
        <div className="flex min-w-0 items-center gap-2.5">
          <span className="grid size-8 shrink-0 place-items-center rounded-md" style={{ backgroundColor: `${color}26` }}>
            <Server className="size-4" style={{ color }} />
          </span>
          <div className="min-w-0">
            <p className="truncate font-mono text-sm text-ink" title={node.id}>
              {node.id}
            </p>
            <p className="truncate text-xs text-ink-3">{node.rpcAddress || "—"}</p>
          </div>
        </div>
        {node.live ? (
          <span className="inline-flex items-center gap-1.5 text-xs text-ink-2">
            <span className="live-dot size-2 rounded-full bg-good" aria-hidden /> live
          </span>
        ) : (
          <span className="inline-flex items-center gap-1.5 text-xs text-ink-3">
            <span className="size-2 rounded-full bg-ink-3" aria-hidden /> stale
          </span>
        )}
      </div>
      <div className="mt-4 grid grid-cols-2 gap-3 text-sm">
        <div>
          <p className="text-xs text-ink-3">Partitions</p>
          <p className="tabular font-semibold">{node.partitionsOwned ?? 0}</p>
        </div>
        <div>
          <p className="text-xs text-ink-3">Heartbeat</p>
          <p className="tabular text-ink-2">{ago(node.heartbeatAt)}</p>
        </div>
      </div>
    </div>
  );
}

// PartitionGrid shows every partition coloured by its owner. Hovering shows
// the fencing epoch; the table view is the accessible alternative.
export function PartitionGrid({ partitions, colors }: { partitions: Partition[]; colors: Map<string, string> }) {
  const [view, setView] = useState<"grid" | "table">("grid");
  const now = useNow();
  const owner = (p: Partition) =>
    p.ownerNode && p.leaseExpiresAt && new Date(p.leaseExpiresAt).getTime() > now ? p.ownerNode : undefined;

  return (
    <div>
      <div className="mb-3 flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-center gap-3 text-xs text-ink-2">
          {[...colors.entries()].map(([id, c]) => (
            <span key={id} className="inline-flex items-center gap-1.5">
              <span className="size-2.5 rounded-sm" style={{ backgroundColor: c }} aria-hidden />
              <span className="font-mono">{id}</span>
            </span>
          ))}
          <span className="inline-flex items-center gap-1.5">
            <span className="hatch size-2.5 rounded-sm border border-line-strong" aria-hidden />
            unowned
          </span>
        </div>
        <div role="tablist" aria-label="Partition view" className="flex rounded-md border border-line p-0.5 text-xs">
          {(["grid", "table"] as const).map((v) => (
            <button
              key={v}
              role="tab"
              aria-selected={view === v}
              onClick={() => setView(v)}
              className={cx("rounded px-2 py-1 capitalize", view === v ? "bg-raised text-ink" : "text-ink-3 hover:text-ink")}
            >
              {v}
            </button>
          ))}
        </div>
      </div>
      {view === "grid" ? (
        <div className="grid grid-cols-8 gap-[2px] sm:grid-cols-16">
          {partitions.map((p) => {
            const o = owner(p);
            const c = o ? colors.get(o) : undefined;
            const due = num(p.dueCount);
            return (
              <div
                key={p.id ?? 0}
                title={`Partition ${p.id ?? 0} · ${o ?? "unowned"} · epoch ${p.epoch ?? 0}${due ? ` · ${due} due` : ""}`}
                className={cx(
                  "relative aspect-square rounded-[3px] transition-colors duration-200",
                  !c && "hatch border border-line-strong",
                )}
                style={c ? { backgroundColor: c } : undefined}
              >
                {due > 0 && <span className="absolute right-0.5 top-0.5 size-1.5 rounded-full bg-white/90" aria-hidden />}
              </div>
            );
          })}
        </div>
      ) : (
        <div className="max-h-80 overflow-y-auto">
          <Table>
            <thead>
              <tr>
                <Th>Partition</Th>
                <Th>Owner</Th>
                <Th className="text-right">Epoch</Th>
                <Th className="text-right">Due now</Th>
              </tr>
            </thead>
            <tbody>
              {partitions.map((p) => (
                <tr key={p.id ?? 0}>
                  <Td className="tabular">{p.id ?? 0}</Td>
                  <Td className="font-mono text-xs">{owner(p) ?? "unowned"}</Td>
                  <Td className="tabular text-right">{p.epoch ?? 0}</Td>
                  <Td className="tabular text-right">{fmtInt(p.dueCount)}</Td>
                </tr>
              ))}
            </tbody>
          </Table>
        </div>
      )}
      <p className="mt-2 text-xs text-ink-3">A white dot marks a partition with due jobs waiting for promotion.</p>
    </div>
  );
}
