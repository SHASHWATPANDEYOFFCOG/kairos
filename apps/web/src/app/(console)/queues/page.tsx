"use client";

import { Layers, Pause, Play, Plus } from "lucide-react";
import Link from "next/link";
import { useState } from "react";
import { StackedDepthBar } from "@/components/depth-bar";
import { Button, Card, EmptyState, ErrorState, Field, Input, LoadingRows, PageHeader, Table, Tag, Td, Th } from "@/components/ui";
import { fmtRate } from "@/lib/format";
import { useRpc, useRpcAction } from "@/lib/hooks";
import { useSession } from "@/lib/session";
import type { Queue, QueueStats } from "@/lib/types";

function QueueRow({ queue }: { queue: Queue }) {
  const { can } = useSession();
  const stats = useRpc<QueueStats>("kairos.v1.QueueService/GetQueueStats", { name: queue.name }, { live: true });
  const pause = useRpcAction<{ name: string }>("kairos.v1.QueueService/PauseQueue", ["kairos.v1.QueueService"]);
  const resume = useRpcAction<{ name: string }>("kairos.v1.QueueService/ResumeQueue", ["kairos.v1.QueueService"]);
  const s = stats.data;
  return (
    <tr className="hover:bg-raised/40">
      <Td>
        <div className="flex items-center gap-2">
          <Link href={`/queues/${encodeURIComponent(queue.name)}`} className="font-mono text-sm text-ink hover:text-accent">
            {queue.name}
          </Link>
          {queue.system && <Tag tone="ai">system</Tag>}
          {queue.paused && <Tag tone="warning">paused</Tag>}
        </div>
      </Td>
      <Td className="w-[32%]">{s ? <StackedDepthBar depth={s.depthByState} compact /> : <div className="h-2 rounded-full bg-raised" />}</Td>
      <Td className="tabular text-right text-ink-2">
        {s?.inflight ?? 0}
        <span className="text-ink-3">/{queue.maxConcurrency ?? 0}</span>
      </Td>
      <Td className="tabular text-right text-ink-2">{fmtRate(s?.dispatchedPerSec)}</Td>
      <Td className="tabular text-right text-ink-2">{queue.weight ?? 0}</Td>
      <Td className="tabular text-right text-ink-2">{queue.rateLimitPerSec ? `${queue.rateLimitPerSec}/s` : "—"}</Td>
      <Td className="text-right">
        {can("admin") &&
          (queue.paused ? (
            <Button size="sm" variant="ghost" busy={resume.isPending} onClick={() => resume.mutate({ name: queue.name })}>
              <Play className="size-3.5" /> Resume
            </Button>
          ) : (
            <Button size="sm" variant="ghost" busy={pause.isPending} onClick={() => pause.mutate({ name: queue.name })}>
              <Pause className="size-3.5" /> Pause
            </Button>
          ))}
      </Td>
    </tr>
  );
}

function CreateQueue({ onDone }: { onDone: () => void }) {
  const create = useRpcAction<Record<string, unknown>>("kairos.v1.QueueService/CreateQueue", ["kairos.v1.QueueService"]);
  return (
    <Card title="New queue" className="mb-6">
      <form
        className="grid gap-4 sm:grid-cols-2 lg:grid-cols-5"
        onSubmit={(e) => {
          e.preventDefault();
          const f = new FormData(e.currentTarget);
          create.mutate(
            {
              name: f.get("name"),
              weight: Number(f.get("weight")),
              maxConcurrency: Number(f.get("maxConcurrency")),
              rateLimitPerSec: Number(f.get("rate")),
              defaultMaxAttempts: Number(f.get("attempts")),
            },
            { onSuccess: onDone },
          );
        }}
      >
        <Field label="Name" hint="Lowercase, digits, . _ -">
          <Input name="name" required pattern="[a-z0-9][a-z0-9._\-]{0,62}" placeholder="emails" />
        </Field>
        <Field label="Weight" hint="Fair-share weight, 1–100">
          <Input name="weight" type="number" min={1} max={100} defaultValue={1} required />
        </Field>
        <Field label="Max concurrency">
          <Input name="maxConcurrency" type="number" min={1} defaultValue={10} required />
        </Field>
        <Field label="Rate limit / s" hint="0 = unlimited">
          <Input name="rate" type="number" min={0} defaultValue={0} />
        </Field>
        <Field label="Max attempts">
          <Input name="attempts" type="number" min={1} max={100} defaultValue={5} />
        </Field>
        <div className="flex items-center gap-2 sm:col-span-2 lg:col-span-5">
          <Button type="submit" variant="primary" busy={create.isPending}>
            Create queue
          </Button>
          <Button type="button" variant="ghost" onClick={onDone}>
            Cancel
          </Button>
        </div>
        {create.error ? (
          <div className="sm:col-span-2 lg:col-span-5">
            <ErrorState error={create.error} />
          </div>
        ) : null}
      </form>
    </Card>
  );
}

export default function QueuesPage() {
  const { can } = useSession();
  const [creating, setCreating] = useState(false);
  const queues = useRpc<{ queues?: Queue[] }>("kairos.v1.QueueService/ListQueues", { pageSize: 200 }, { live: true });
  const list = queues.data?.queues ?? [];
  return (
    <>
      <PageHeader
        title="Queues"
        description="Depth by state, in-flight against the concurrency cap, and dispatch rate per queue."
        actions={
          can("admin") && !creating ? (
            <Button variant="primary" onClick={() => setCreating(true)}>
              <Plus className="size-4" /> New queue
            </Button>
          ) : null
        }
      />
      {creating && <CreateQueue onDone={() => setCreating(false)} />}
      <Card bodyClassName="pb-1">
        {queues.isLoading ? (
          <LoadingRows />
        ) : queues.error ? (
          <ErrorState error={queues.error} onRetry={() => void queues.refetch()} />
        ) : list.length === 0 ? (
          <EmptyState title="No queues yet" icon={Layers}>
            Create a queue, then enqueue jobs to it from an SDK or with curl.
          </EmptyState>
        ) : (
          <Table>
            <thead>
              <tr>
                <Th>Queue</Th>
                <Th>Depth by state</Th>
                <Th className="text-right">In flight</Th>
                <Th className="text-right">Dispatch/s</Th>
                <Th className="text-right">Weight</Th>
                <Th className="text-right">Rate limit</Th>
                <Th>
                  <span className="sr-only">Actions</span>
                </Th>
              </tr>
            </thead>
            <tbody>
              {list.map((q) => (
                <QueueRow key={q.id} queue={q} />
              ))}
            </tbody>
          </Table>
        )}
      </Card>
    </>
  );
}
