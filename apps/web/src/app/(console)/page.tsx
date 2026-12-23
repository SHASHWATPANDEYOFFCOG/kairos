"use client";

import { useQueries } from "@tanstack/react-query";
import { Server } from "lucide-react";
import { KpiCard, NodeCard, nodeColors, PartitionGrid } from "@/components/cluster";
import { Card, EmptyState, ErrorState, LoadingRows, PageHeader, Skeleton } from "@/components/ui";
import { ago, durationSeconds, fmtInt, fmtRate, fmtSeconds, num } from "@/lib/format";
import { LIVE_MS, useNow, useRpc } from "@/lib/hooks";
import { useSession } from "@/lib/session";
import type { ClusterEvent, ClusterNode, Partition, Queue, QueueStats } from "@/lib/types";

const EVENT_LABEL: Record<string, string> = {
  partition_acquired: "acquired partition",
  partition_released: "released partition",
  partition_renew_failed: "lost lease on partition",
  node_joined: "joined the cluster",
  node_left: "left the cluster",
};

function useQueueTotals(queues: Queue[] | undefined) {
  const { call } = useSession();
  const stats = useQueries({
    queries: (queues ?? []).map((q) => ({
      queryKey: ["kairos.v1.QueueService/GetQueueStats", { name: q.name }],
      queryFn: () => call<QueueStats>("kairos.v1.QueueService/GetQueueStats", { name: q.name }),
      refetchInterval: LIVE_MS,
    })),
  });
  let ready = 0;
  let leased = 0;
  let rate = 0;
  let lag = 0;
  for (const s of stats) {
    ready += num(s.data?.depthByState?.ready);
    leased += s.data?.inflight ?? 0;
    rate += s.data?.dispatchedPerSec ?? 0;
    lag = Math.max(lag, durationSeconds(s.data?.oldestReadyLag));
  }
  return { ready, leased, rate, lag, loading: stats.some((s) => s.isLoading) };
}

export default function ClusterPage() {
  const nodes = useRpc<{ nodes?: ClusterNode[] }>("kairos.v1.ClusterService/ListNodes", {}, { live: true });
  const parts = useRpc<{ partitions?: Partition[] }>("kairos.v1.ClusterService/ListPartitions", {}, { live: true });
  const events = useRpc<{ events?: ClusterEvent[] }>("kairos.v1.ClusterService/ListClusterEvents", { limit: 200 }, { live: true });
  const queues = useRpc<{ queues?: Queue[] }>("kairos.v1.QueueService/ListQueues", { pageSize: 200 }, { live: true });
  const totals = useQueueTotals(queues.data?.queues);
  const now = useNow();

  const nodeList = nodes.data?.nodes ?? [];
  const live = nodeList.filter((n) => n.live);
  const colors = nodeColors(nodeList);
  const partitions = parts.data?.partitions ?? [];
  const owned = partitions.filter((p) => p.ownerNode && p.leaseExpiresAt && new Date(p.leaseExpiresAt).getTime() > now).length;
  const due = partitions.reduce((a, p) => a + num(p.dueCount), 0);
  const evs = events.data?.events ?? [];
  const losses = evs.filter((e) => e.kind === "partition_renew_failed").length;

  return (
    <>
      <PageHeader
        title="Cluster"
        description="Live view of scheduler nodes, partition ownership and job flow. Refreshes every 2 seconds."
      />
      {nodes.error ? (
        <ErrorState error={nodes.error} onRetry={() => void nodes.refetch()} />
      ) : (
        <>
          <div className="grid grid-cols-2 gap-3 lg:grid-cols-6">
            <KpiCard label="Live nodes" value={nodes.isLoading ? "—" : `${live.length}`} hint={`${nodeList.length} registered`} />
            <KpiCard
              label="Partitions owned"
              value={parts.isLoading ? "—" : `${owned}/${partitions.length}`}
              tone={!parts.isLoading && partitions.length > 0 && owned < partitions.length ? "warning" : undefined}
            />
            <KpiCard label="Ready backlog" value={totals.loading ? "—" : fmtInt(totals.ready)} hint="jobs waiting for a worker" />
            <KpiCard label="In flight" value={totals.loading ? "—" : fmtInt(totals.leased)} hint={`${fmtRate(totals.rate)} dispatched/s`} />
            <KpiCard label="Oldest ready" value={totals.loading ? "—" : totals.lag > 0 ? fmtSeconds(totals.lag) : "0 s"} hint={`${fmtInt(due)} due for promotion`} />
            <KpiCard label="Lease losses (1 h)" value={events.isLoading ? "—" : `${losses}`} tone={losses > 0 ? "critical" : undefined} />
          </div>

          <div className="mt-6 grid gap-6 xl:grid-cols-[minmax(0,1fr)_380px]">
            <div className="space-y-6">
              <Card title="Partition ownership">
                {parts.isLoading ? (
                  <Skeleton className="h-40 w-full" />
                ) : parts.error ? (
                  <ErrorState error={parts.error} />
                ) : (
                  <PartitionGrid partitions={partitions} colors={colors} />
                )}
              </Card>
              <section aria-label="Nodes">
                <h2 className="mb-3 text-sm font-medium text-ink">Nodes</h2>
                {nodes.isLoading ? (
                  <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
                    {[0, 1, 2].map((i) => (
                      <Skeleton key={i} className="h-32" />
                    ))}
                  </div>
                ) : nodeList.length === 0 ? (
                  <Card>
                    <EmptyState title="No scheduler nodes registered" icon={Server}>
                      Start <code className="font-mono text-xs">kairos-server</code>; each replica registers itself and acquires partitions.
                    </EmptyState>
                  </Card>
                ) : (
                  <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
                    {nodeList.map((n) => (
                      <NodeCard key={n.id} node={n} color={colors.get(n.id) ?? "#7f889a"} />
                    ))}
                  </div>
                )}
              </section>
            </div>

            <Card title="Event log" bodyClassName="p-0">
              {events.isLoading ? (
                <div className="p-4">
                  <LoadingRows rows={8} />
                </div>
              ) : evs.length === 0 ? (
                <EmptyState title="No cluster events in the last hour" />
              ) : (
                <ol className="max-h-[640px] divide-y divide-line/60 overflow-y-auto" aria-live="polite">
                  {evs.slice(0, 100).map((e) => (
                    <li key={e.id} className="flex items-start gap-3 px-4 py-2.5 text-sm">
                      <span
                        className="mt-1.5 size-2 shrink-0 rounded-full"
                        style={{
                          backgroundColor:
                            e.kind === "partition_renew_failed" ? "#dc3c3d" : colors.get(e.nodeId ?? "") ?? "#7f889a",
                        }}
                        aria-hidden
                      />
                      <div className="min-w-0 flex-1">
                        <p className="text-ink-2">
                          <span className="font-mono text-xs text-ink">{e.nodeId}</span> {EVENT_LABEL[e.kind] ?? e.kind}
                          {e.kind.startsWith("partition") && (
                            <>
                              {" "}
                              <span className="tabular text-ink">{e.partitionId ?? 0}</span>
                              <span className="text-ink-3"> · epoch {e.epoch ?? 0}</span>
                            </>
                          )}
                        </p>
                        <p className="text-xs text-ink-3">{ago(e.at)}</p>
                      </div>
                    </li>
                  ))}
                </ol>
              )}
            </Card>
          </div>
        </>
      )}
    </>
  );
}
