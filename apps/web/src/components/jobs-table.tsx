"use client";

import Link from "next/link";
import { ago, shortId } from "@/lib/format";
import type { Job } from "@/lib/types";
import { StateBadge } from "./state-badge";
import { Table, Td, Th } from "./ui";

export function JobsTable({ jobs, showError }: { jobs: Job[]; showError?: boolean }) {
  return (
    <Table>
      <thead>
        <tr>
          <Th>Job</Th>
          <Th>State</Th>
          <Th>Queue</Th>
          <Th>Kind</Th>
          <Th className="text-right">Attempts</Th>
          <Th>{showError ? "Last error" : "Created"}</Th>
        </tr>
      </thead>
      <tbody>
        {jobs.map((j) => (
          <tr key={j.id} className="hover:bg-raised/40">
            <Td>
              <Link href={`/jobs/${j.id}`} className="font-mono text-xs text-ink hover:text-accent" title={j.id}>
                …{shortId(j.id, 12)}
              </Link>
            </Td>
            <Td>
              <StateBadge state={j.state} />
            </Td>
            <Td className="font-mono text-xs text-ink-2">{j.queue}</Td>
            <Td className="font-mono text-xs text-ink-2">{j.kind}</Td>
            <Td className="tabular text-right text-ink-2">
              {j.attempts ?? 0}
              <span className="text-ink-3">/{j.maxAttempts ?? 0}</span>
            </Td>
            <Td className="max-w-[360px] truncate text-xs text-ink-2" >
              {showError ? <span title={j.lastError}>{j.lastError || "—"}</span> : ago(j.createdAt)}
            </Td>
          </tr>
        ))}
      </tbody>
    </Table>
  );
}
