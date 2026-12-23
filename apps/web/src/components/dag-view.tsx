"use client";

import { GitBranch, Moon, Square } from "lucide-react";
import Link from "next/link";
import { useMemo, useState } from "react";
import { ago, stateName } from "@/lib/format";
import type { RunNode } from "@/lib/types";
import { STATE_COLOR, StateBadge } from "./state-badge";
import { cx, Table, Td, Th } from "./ui";

const W = 184;
const H = 64;
const GX = 72;
const GY = 20;

interface Placed {
  node: RunNode;
  x: number;
  y: number;
}

// Layered layout: a node's column is its longest-path depth from a root.
function layout(nodes: RunNode[]): { placed: Map<string, Placed>; width: number; height: number } {
  const byName = new Map(nodes.map((n) => [n.node, n]));
  const depth = new Map<string, number>();
  const visit = (name: string, seen: Set<string>): number => {
    if (depth.has(name)) return depth.get(name)!;
    if (seen.has(name)) return 0;
    seen.add(name);
    const deps = byName.get(name)?.dependsOn ?? [];
    const d = deps.length === 0 ? 0 : Math.max(...deps.map((p) => visit(p, seen) + 1));
    depth.set(name, d);
    return d;
  };
  nodes.forEach((n) => visit(n.node, new Set()));
  const cols: RunNode[][] = [];
  nodes.forEach((n) => {
    const d = depth.get(n.node) ?? 0;
    (cols[d] ??= []).push(n);
  });
  const placed = new Map<string, Placed>();
  const tallest = Math.max(1, ...cols.map((c) => c?.length ?? 0));
  const height = tallest * (H + GY) - GY;
  cols.forEach((col, ci) => {
    const offset = (height - (col.length * (H + GY) - GY)) / 2;
    col.forEach((n, ri) => placed.set(n.node, { node: n, x: ci * (W + GX), y: offset + ri * (H + GY) }));
  });
  return { placed, width: cols.length * (W + GX) - GX, height };
}

function KindIcon({ kind }: { kind?: string }) {
  if (kind === "sleep") return <Moon className="size-3.5" />;
  if (kind === "branch") return <GitBranch className="size-3.5" />;
  return <Square className="size-3.5" />;
}

export function DagView({ nodes }: { nodes: RunNode[] }) {
  const [view, setView] = useState<"graph" | "list">("graph");
  const { placed, width, height } = useMemo(() => layout(nodes), [nodes]);
  const pad = 8;

  return (
    <div>
      <div className="mb-3 flex justify-end">
        <div role="tablist" aria-label="Workflow view" className="flex rounded-md border border-line p-0.5 text-xs">
          {(["graph", "list"] as const).map((v) => (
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
      {view === "graph" ? (
        <div className="overflow-x-auto">
          <div className="relative" style={{ width: width + pad * 2, height: height + pad * 2 }}>
            <svg width={width + pad * 2} height={height + pad * 2} className="absolute inset-0" aria-hidden>
              <defs>
                <marker id="arrow" viewBox="0 0 8 8" refX="7" refY="4" markerWidth="7" markerHeight="7" orient="auto">
                  <path d="M0,0 L8,4 L0,8 z" fill="#4a5265" />
                </marker>
              </defs>
              {[...placed.values()].flatMap(({ node, x, y }) =>
                (node.dependsOn ?? []).map((p) => {
                  const from = placed.get(p);
                  if (!from) return null;
                  const x1 = from.x + W + pad;
                  const y1 = from.y + H / 2 + pad;
                  const x2 = x + pad - 2;
                  const y2 = y + H / 2 + pad;
                  const mx = (x1 + x2) / 2;
                  const skipped = stateName(node.state) === "skipped";
                  return (
                    <g key={`${p}->${node.node}`}>
                      <path
                        d={`M${x1},${y1} C${mx},${y1} ${mx},${y2} ${x2},${y2}`}
                        fill="none"
                        stroke={skipped ? "#3a4152" : "#4a5265"}
                        strokeWidth={1.5}
                        strokeDasharray={skipped ? "4 4" : undefined}
                        markerEnd="url(#arrow)"
                      />
                      {node.when && from.node.kind === "branch" && (
                        <text x={mx} y={(y1 + y2) / 2 - 6} textAnchor="middle" className="fill-[#a8b0bf] font-mono text-[10px]">
                          {node.when.length > 26 ? `${node.when.slice(0, 25)}…` : node.when}
                        </text>
                      )}
                    </g>
                  );
                }),
              )}
            </svg>
            {[...placed.values()].map(({ node, x, y }) => {
              const s = stateName(node.state);
              const color = STATE_COLOR[s] ?? "#7f889a";
              const sleeping = node.kind === "sleep" && s === "scheduled" && node.runAt;
              const inner = (
                <>
                  <div className="flex items-center justify-between gap-2">
                    <span className="flex min-w-0 items-center gap-1.5 text-ink-2">
                      <KindIcon kind={node.kind} />
                      <span className="truncate font-mono text-xs text-ink">{node.node}</span>
                    </span>
                  </div>
                  <div className="mt-1.5 flex items-center justify-between gap-2 text-[11px]">
                    <span className="inline-flex items-center gap-1 text-ink-2">
                      <span className="size-1.5 rounded-full" style={{ backgroundColor: color }} aria-hidden />
                      {s}
                    </span>
                    {sleeping && <span className="tabular text-ink-3">wakes {ago(node.runAt)}</span>}
                  </div>
                </>
              );
              const cls = cx(
                "absolute rounded-md border bg-raised px-2.5 py-2 transition-colors duration-200",
                s === "skipped" && "hatch",
              );
              const style = { left: x + pad, top: y + pad, width: W, height: H, borderColor: `${color}88` };
              return node.jobId ? (
                <Link key={node.node} href={`/jobs/${node.jobId}`} className={cx(cls, "hover:bg-[#1f2430]")} style={style}>
                  {inner}
                </Link>
              ) : (
                <div key={node.node} className={cls} style={style}>
                  {inner}
                </div>
              );
            })}
          </div>
        </div>
      ) : (
        <Table>
          <thead>
            <tr>
              <Th>Node</Th>
              <Th>Kind</Th>
              <Th>State</Th>
              <Th>Depends on</Th>
              <Th>Condition</Th>
            </tr>
          </thead>
          <tbody>
            {nodes.map((n) => (
              <tr key={n.node}>
                <Td className="font-mono text-xs">
                  {n.jobId ? (
                    <Link href={`/jobs/${n.jobId}`} className="hover:text-accent">
                      {n.node}
                    </Link>
                  ) : (
                    n.node
                  )}
                </Td>
                <Td className="text-xs text-ink-2">{n.kind}</Td>
                <Td>
                  <StateBadge state={n.state} />
                </Td>
                <Td className="font-mono text-xs text-ink-2">{(n.dependsOn ?? []).join(", ") || "—"}</Td>
                <Td className="font-mono text-xs text-ink-2">{n.when || "—"}</Td>
              </tr>
            ))}
          </tbody>
        </Table>
      )}
    </div>
  );
}
