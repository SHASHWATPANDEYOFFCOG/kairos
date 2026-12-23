"use client";

import { Fingerprint } from "lucide-react";
import Link from "next/link";
import { Card, EmptyState, ErrorState, LoadingRows, PageHeader, Table, Td, Th } from "@/components/ui";
import { ago, fmtInt, num } from "@/lib/format";
import { useRpc } from "@/lib/hooks";
import type { FailureGroup } from "@/lib/types";
import { DailyBars } from "./sparkline";

export default function FailuresPage() {
  const q = useRpc<{ groups?: FailureGroup[] }>("kairos.v1.AiService/ListFailureGroups", { pageSize: 100 }, { live: true });
  const groups = q.data?.groups ?? [];
  return (
    <>
      <PageHeader
        title="Failure groups"
        description="Dead jobs grouped by their normalised error signature. Each group collects its triages, similar failures and incident notes."
      />
      <Card bodyClassName="px-4 pb-0 pt-3">
        {q.isLoading ? (
          <div className="pb-4">
            <LoadingRows />
          </div>
        ) : q.error ? (
          <div className="pb-4">
            <ErrorState error={q.error} onRetry={() => q.refetch()} />
          </div>
        ) : groups.length === 0 ? (
          <EmptyState title="No failure groups yet" icon={Fingerprint}>
            Groups appear when dead jobs are triaged. Enable AI features in Settings to start.
          </EmptyState>
        ) : (
          <Table>
            <thead>
              <tr>
                <Th>Signature</Th>
                <Th>Kind · queue</Th>
                <Th className="text-right">Occurrences</Th>
                <Th>Last 14 days</Th>
                <Th>Last seen</Th>
              </tr>
            </thead>
            <tbody>
              {groups.map((g) => {
                const counts = (g.dailyCounts ?? []).map(num);
                return (
                  <tr key={g.id} className="hover:bg-raised/40">
                    <Td className="max-w-[28rem]">
                      <Link href={`/failures/${g.id}`} className="block truncate font-mono text-xs text-ink hover:text-accent" title={g.signature}>
                        {g.signature || "(empty error)"}
                      </Link>
                    </Td>
                    <Td>
                      <span className="text-sm text-ink">{g.kind}</span>
                      <span className="text-xs text-ink-3"> · {g.queue}</span>
                    </Td>
                    <Td className="tabular text-right text-ink">{fmtInt(g.occurrences)}</Td>
                    <Td>
                      <DailyBars counts={counts} label={`${counts.reduce((a, b) => a + b, 0)} triaged in the last 14 days`} />
                    </Td>
                    <Td className="text-xs text-ink-2">{ago(g.lastSeenAt)}</Td>
                  </tr>
                );
              })}
            </tbody>
          </Table>
        )}
      </Card>
    </>
  );
}
