"use client";

import { ArrowLeft, Pause, Play } from "lucide-react";
import Link from "next/link";
import { useParams } from "next/navigation";
import { useState } from "react";
import { KpiCard } from "@/components/cluster";
import { StackedDepthBar } from "@/components/depth-bar";
import { JobsTable } from "@/components/jobs-table";
import { Button, Card, Dl, EmptyState, ErrorState, Field, Input, LoadingRows, PageHeader, Skeleton, Tag } from "@/components/ui";
import { durationSeconds, fmtPct, fmtRate, fmtSeconds } from "@/lib/format";
import { useRpc, useRpcAction } from "@/lib/hooks";
import { useSession } from "@/lib/session";
import type { Job, Queue, QueueStats } from "@/lib/types";

function EditQueue({ queue, onDone }: { queue: Queue; onDone: () => void }) {
  const update = useRpcAction<Record<string, unknown>>("kairos.v1.QueueService/UpdateQueue", ["kairos.v1.QueueService"]);
  return (
    <form
      className="grid gap-4 sm:grid-cols-2"
      onSubmit={(e) => {
        e.preventDefault();
        const f = new FormData(e.currentTarget);
        update.mutate(
          {
            name: queue.name,
            weight: Number(f.get("weight")),
            maxConcurrency: Number(f.get("maxConcurrency")),
            rateLimitPerSec: Number(f.get("rate")),
            defaultMaxAttempts: Number(f.get("attempts")),
          },
          { onSuccess: onDone },
        );
      }}
    >
      <Field label="Weight">
        <Input name="weight" type="number" min={1} max={100} defaultValue={queue.weight ?? 1} />
      </Field>
      <Field label="Max concurrency">
        <Input name="maxConcurrency" type="number" min={1} defaultValue={queue.maxConcurrency ?? 1} />
      </Field>
      <Field label="Rate limit / s">
        <Input name="rate" type="number" min={0} defaultValue={queue.rateLimitPerSec ?? 0} />
      </Field>
      <Field label="Default max attempts">
        <Input name="attempts" type="number" min={1} max={100} defaultValue={queue.defaultMaxAttempts ?? 5} />
      </Field>
      <div className="flex gap-2 sm:col-span-2">
        <Button type="submit" variant="primary" busy={update.isPending}>
          Save
        </Button>
        <Button type="button" variant="ghost" onClick={onDone}>
          Cancel
        </Button>
      </div>
      {update.error ? (
        <div className="sm:col-span-2">
          <ErrorState error={update.error} />
        </div>
      ) : null}
    </form>
  );
}

export default function QueueDetailPage() {
  const { name: raw } = useParams<{ name: string }>();
  const name = decodeURIComponent(raw);
  const { can } = useSession();
  const [editing, setEditing] = useState(false);
  const queues = useRpc<{ queues?: Queue[] }>("kairos.v1.QueueService/ListQueues", { pageSize: 200 }, { live: true });
  const stats = useRpc<QueueStats>("kairos.v1.QueueService/GetQueueStats", { name }, { live: true });
  const jobs = useRpc<{ jobs?: Job[] }>("kairos.v1.JobService/ListJobs", { queue: name, pageSize: 25 }, { live: true });
  const pause = useRpcAction<{ name: string }>("kairos.v1.QueueService/PauseQueue", ["kairos.v1.QueueService"]);
  const resume = useRpcAction<{ name: string }>("kairos.v1.QueueService/ResumeQueue", ["kairos.v1.QueueService"]);
  const queue = queues.data?.queues?.find((q) => q.name === name);
  const s = stats.data;
  const lag = durationSeconds(s?.oldestReadyLag);

  return (
    <>
      <Link href="/queues" className="mb-3 inline-flex items-center gap-1 text-sm text-ink-2 hover:text-ink">
        <ArrowLeft className="size-4" /> Queues
      </Link>
      <PageHeader
        title={name}
        description={
          <span className="inline-flex items-center gap-2">
            {queue?.system && <Tag tone="ai">system queue</Tag>}
            {queue?.paused ? <Tag tone="warning">paused: not dispatching</Tag> : <span>Dispatching</span>}
          </span>
        }
        actions={
          queue && can("admin") ? (
            queue.paused ? (
              <Button busy={resume.isPending} onClick={() => resume.mutate({ name })}>
                <Play className="size-4" /> Resume
              </Button>
            ) : (
              <Button busy={pause.isPending} onClick={() => pause.mutate({ name })}>
                <Pause className="size-4" /> Pause
              </Button>
            )
          ) : null
        }
      />
      {stats.error ? (
        <ErrorState error={stats.error} onRetry={() => void stats.refetch()} />
      ) : (
        <>
          <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
            <KpiCard label="In flight" value={s ? `${s.inflight ?? 0}/${queue?.maxConcurrency ?? "—"}` : "—"} />
            <KpiCard label="Dispatched / s" value={s ? fmtRate(s.dispatchedPerSec) : "—"} hint="last minute" />
            <KpiCard label="Oldest ready" value={s ? (lag > 0 ? fmtSeconds(lag) : "0 s") : "—"} tone={lag > 60 ? "warning" : undefined} />
            <KpiCard
              label="Fair share"
              value={s ? fmtPct(s.fairnessShare) : "—"}
              hint={s ? `configured weight share ${fmtPct(s.weightShare)}` : undefined}
            />
          </div>
          <div className="mt-6 grid gap-6 lg:grid-cols-[minmax(0,1fr)_360px]">
            <Card title="Depth by state">{s ? <StackedDepthBar depth={s.depthByState} /> : <Skeleton className="h-10" />}</Card>
            <Card
              title="Configuration"
              actions={
                queue && can("admin") && !editing ? (
                  <Button size="sm" variant="ghost" onClick={() => setEditing(true)}>
                    Edit
                  </Button>
                ) : null
              }
            >
              {!queue ? (
                <Skeleton className="h-24" />
              ) : editing ? (
                <EditQueue queue={queue} onDone={() => setEditing(false)} />
              ) : (
                <Dl
                  items={[
                    ["Weight", queue.weight ?? 0],
                    ["Max concurrency", queue.maxConcurrency ?? 0],
                    ["Rate limit", queue.rateLimitPerSec ? `${queue.rateLimitPerSec}/s` : "unlimited"],
                    ["Max attempts", queue.defaultMaxAttempts ?? 0],
                    ["Timeout", `${queue.defaultTimeoutSeconds ?? 0} s`],
                    ["Backoff", `${queue.backoffBaseMs ?? 0} ms → ${Math.round((queue.backoffMaxMs ?? 0) / 1000)} s`],
                  ]}
                />
              )}
            </Card>
          </div>
        </>
      )}
      <Card
        title="Recent jobs"
        className="mt-6"
        actions={
          <Link href={`/jobs?queue=${encodeURIComponent(name)}`} className="text-xs text-accent hover:underline">
            Search all
          </Link>
        }
        bodyClassName="pb-1"
      >
        {jobs.isLoading ? (
          <LoadingRows />
        ) : jobs.error ? (
          <ErrorState error={jobs.error} />
        ) : (jobs.data?.jobs ?? []).length === 0 ? (
          <EmptyState title="No jobs in this queue yet" />
        ) : (
          <JobsTable jobs={jobs.data?.jobs ?? []} />
        )}
      </Card>
    </>
  );
}
