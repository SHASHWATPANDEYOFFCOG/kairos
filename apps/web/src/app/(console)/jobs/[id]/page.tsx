"use client";

import { ArrowLeft, ArrowRight, Ban, RotateCcw } from "lucide-react";
import Link from "next/link";
import { useParams } from "next/navigation";
import { JsonViewer } from "@/components/json-viewer";
import { StateBadge } from "@/components/state-badge";
import { TriagePanel } from "@/components/triage-panel";
import { Button, Card, CopyId, Dl, EmptyState, ErrorState, LoadingRows, PageHeader, Skeleton, Table, Td, Th } from "@/components/ui";
import { ago, fmtSeconds, fmtTime, stateName, TERMINAL } from "@/lib/format";
import { useRpc, useRpcAction } from "@/lib/hooks";
import { useSession } from "@/lib/session";
import type { Attempt, Job, JobEvent } from "@/lib/types";

function Timeline({ events }: { events: JobEvent[] }) {
  if (events.length === 0) return <EmptyState title="No state changes recorded yet" />;
  return (
    <ol className="relative ml-2 border-l border-line">
      {events.map((e) => (
        <li key={e.id} className="relative pb-5 pl-5 last:pb-0">
          <span className="absolute -left-[5px] top-1.5 size-2.5 rounded-full border-2 border-surface bg-ink-3" aria-hidden />
          <div className="flex flex-wrap items-center gap-2 text-sm">
            {e.fromState && <StateBadge state={e.fromState} />}
            {e.fromState && <ArrowRight className="size-3.5 text-ink-3" aria-label="to" />}
            <StateBadge state={e.toState} />
            <span className="text-xs text-ink-3">{fmtTime(e.at)}</span>
          </div>
          <p className="mt-1 font-mono text-xs text-ink-3">
            {[
              e.actor && `by ${e.actor}`,
              e.nodeId && `node ${e.nodeId}`,
              e.epoch && e.epoch !== "0" && `epoch ${e.epoch}`,
              e.workerId && `worker ${e.workerId}`,
            ]
              .filter(Boolean)
              .join(" · ")}
          </p>
        </li>
      ))}
    </ol>
  );
}

function duration(a: Attempt): string {
  if (!a.startedAt || !a.finishedAt) return "—";
  return fmtSeconds((new Date(a.finishedAt).getTime() - new Date(a.startedAt).getTime()) / 1000);
}

export default function JobDetailPage() {
  const { id } = useParams<{ id: string }>();
  const { can } = useSession();
  const job = useRpc<{ job?: Job }>("kairos.v1.JobService/GetJob", { id }, { live: true });
  const events = useRpc<{ events?: JobEvent[] }>("kairos.v1.JobService/ListJobEvents", { jobId: id }, { live: true });
  const attempts = useRpc<{ attempts?: Attempt[] }>("kairos.v1.JobService/ListAttempts", { jobId: id }, { live: true });
  const retry = useRpcAction<{ id: string }>("kairos.v1.JobService/RetryJob", ["kairos.v1.JobService"]);
  const cancel = useRpcAction<{ id: string }>("kairos.v1.JobService/CancelJob", ["kairos.v1.JobService"]);
  const j = job.data?.job;
  const state = stateName(j?.state);

  return (
    <>
      <Link href="/jobs" className="mb-3 inline-flex items-center gap-1 text-sm text-ink-2 hover:text-ink">
        <ArrowLeft className="size-4" /> Jobs
      </Link>
      {job.error ? (
        <ErrorState error={job.error} onRetry={() => void job.refetch()} />
      ) : !j ? (
        <Skeleton className="h-64" />
      ) : (
        <>
          <PageHeader
            title={j.kind}
            description={
              <span className="flex flex-wrap items-center gap-3">
                <StateBadge state={j.state} />
                <CopyId value={j.id} />
              </span>
            }
            actions={
              can("operator") ? (
                <>
                  {state === "dead" && (
                    <Button busy={retry.isPending} onClick={() => retry.mutate({ id: j.id })}>
                      <RotateCcw className="size-4" /> Retry
                    </Button>
                  )}
                  {!TERMINAL.has(state) && (
                    <Button variant="danger" busy={cancel.isPending} onClick={() => cancel.mutate({ id: j.id })}>
                      <Ban className="size-4" /> Cancel
                    </Button>
                  )}
                </>
              ) : null
            }
          />
          {(retry.error || cancel.error) && (
            <div className="mb-4">
              <ErrorState error={retry.error ?? cancel.error} />
            </div>
          )}
          {j.lastError && (
            <div className="mb-6 rounded-md border border-[#5a2a2c] bg-[#1d1113] p-4">
              <p className="text-xs font-medium text-critical-ink">Last error</p>
              <pre className="mt-1 whitespace-pre-wrap break-words font-mono text-xs text-ink-2">{j.lastError}</pre>
            </div>
          )}
          <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
            <Card title="Details">
              <Dl
                items={[
                  ["Queue", <Link key="q" href={`/queues/${encodeURIComponent(j.queue)}`} className="font-mono hover:text-accent">{j.queue}</Link>],
                  ["Attempts", `${j.attempts ?? 0} of ${j.maxAttempts ?? 0}`],
                  ["Priority", j.priority ?? 0],
                  ["Partition", j.partitionId ?? 0],
                  ["Run at", fmtTime(j.runAt)],
                  ["Created", `${fmtTime(j.createdAt)} (${ago(j.createdAt)})`],
                  ["Finished", fmtTime(j.finishedAt)],
                  ["Timeout", `${j.timeoutSeconds ?? 0} s`],
                  ["Idempotency key", j.idempotencyKey ? <span className="font-mono text-xs">{j.idempotencyKey}</span> : "—"],
                  ["Concurrency key", j.concurrencyKey ? <span className="font-mono text-xs">{j.concurrencyKey}</span> : "—"],
                  ["Leased to", j.leaseWorkerId ? <span className="font-mono text-xs">{j.leaseWorkerId}</span> : "—"],
                  [
                    "Workflow",
                    j.workflowRunId ? (
                      <Link href={`/workflows/runs/${j.workflowRunId}`} className="hover:text-accent">
                        node <span className="font-mono">{j.workflowNode}</span>
                      </Link>
                    ) : (
                      "—"
                    ),
                  ],
                ]}
              />
            </Card>
            <Card title="State timeline">
              {events.isLoading ? <LoadingRows rows={4} /> : events.error ? <ErrorState error={events.error} /> : <Timeline events={events.data?.events ?? []} />}
            </Card>
          </div>

          {state === "dead" && (
            <div className="mt-6">
              <TriagePanel jobId={j.id} />
            </div>
          )}

          <Card title="Attempts" className="mt-6" bodyClassName="pb-1">
            {attempts.isLoading ? (
              <LoadingRows rows={3} />
            ) : (attempts.data?.attempts ?? []).length === 0 ? (
              <EmptyState title="Not attempted yet" />
            ) : (
              <Table>
                <thead>
                  <tr>
                    <Th>#</Th>
                    <Th>Outcome</Th>
                    <Th>Worker</Th>
                    <Th>Node · epoch</Th>
                    <Th>Started</Th>
                    <Th className="text-right">Duration</Th>
                    <Th>Error</Th>
                  </tr>
                </thead>
                <tbody>
                  {(attempts.data?.attempts ?? []).map((a) => (
                    <tr key={a.attempt}>
                      <Td className="tabular">{a.attempt}</Td>
                      <Td className="text-xs">{a.outcome || "running"}</Td>
                      <Td className="font-mono text-xs text-ink-2">{a.workerId}</Td>
                      <Td className="font-mono text-xs text-ink-2">
                        {a.nodeId} · {a.epoch ?? 0}
                      </Td>
                      <Td className="text-xs text-ink-2">{fmtTime(a.startedAt)}</Td>
                      <Td className="tabular text-right text-xs text-ink-2">{duration(a)}</Td>
                      <Td className="max-w-[280px] truncate text-xs text-ink-2">
                        <span title={a.error}>{a.error || "—"}</span>
                      </Td>
                    </tr>
                  ))}
                </tbody>
              </Table>
            )}
          </Card>

          <div className="mt-6 grid gap-6 lg:grid-cols-2">
            <Card title="Payload">
              <JsonViewer value={j.payload} sensitive={j.payloadSensitive} empty="Empty payload" />
            </Card>
            <Card title="Result">
              <JsonViewer value={j.result} empty={state === "succeeded" ? "No result returned" : "No result yet"} />
            </Card>
          </div>
        </>
      )}
    </>
  );
}
