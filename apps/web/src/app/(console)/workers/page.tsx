"use client";

import { Cpu } from "lucide-react";
import { Card, EmptyState, ErrorState, LoadingRows, PageHeader, Table, Tag, Td, Th } from "@/components/ui";
import { ago } from "@/lib/format";
import { useRpc } from "@/lib/hooks";
import type { Worker } from "@/lib/types";

export default function WorkersPage() {
  const workers = useRpc<{ workers?: Worker[] }>("kairos.v1.ClusterService/ListWorkers", {}, { live: true });
  const list = workers.data?.workers ?? [];
  const live = list.filter((w) => w.live).length;
  return (
    <>
      <PageHeader
        title="Workers"
        description={`Processes polling this tenant's queues through the Go or TypeScript SDK, or kairos-worker for HTTP callbacks. ${live} live now.`}
      />
      <Card bodyClassName="pb-1">
        {workers.isLoading ? (
          <LoadingRows />
        ) : workers.error ? (
          <ErrorState error={workers.error} onRetry={() => void workers.refetch()} />
        ) : list.length === 0 ? (
          <EmptyState title="No workers have connected" icon={Cpu}>
            Run a worker with a worker-scoped API key, for example <code className="font-mono text-xs">examples/go-worker</code>.
          </EmptyState>
        ) : (
          <Table>
            <thead>
              <tr>
                <Th>Worker</Th>
                <Th>Status</Th>
                <Th>SDK</Th>
                <Th>Queues</Th>
                <Th className="text-right">In flight</Th>
                <Th>Last seen</Th>
              </tr>
            </thead>
            <tbody>
              {list.map((w) => (
                <tr key={w.id}>
                  <Td className="font-mono text-xs text-ink">{w.id}</Td>
                  <Td>
                    {w.live ? (
                      <span className="inline-flex items-center gap-1.5 text-xs text-ink-2">
                        <span className="size-2 rounded-full bg-good" aria-hidden /> live
                      </span>
                    ) : (
                      <span className="inline-flex items-center gap-1.5 text-xs text-ink-3">
                        <span className="size-2 rounded-full bg-ink-3" aria-hidden /> gone
                      </span>
                    )}
                  </Td>
                  <Td className="text-xs text-ink-2">
                    {w.sdk} <span className="font-mono text-ink-3">{w.sdkVersion}</span>
                  </Td>
                  <Td>
                    <div className="flex flex-wrap gap-1">
                      {(w.queues ?? []).map((q) => (
                        <Tag key={q}>{q}</Tag>
                      ))}
                    </div>
                  </Td>
                  <Td className="tabular text-right text-ink-2">{w.inflight ?? 0}</Td>
                  <Td className="text-xs text-ink-2">{ago(w.lastSeenAt)}</Td>
                </tr>
              ))}
            </tbody>
          </Table>
        )}
      </Card>
    </>
  );
}
