"use client";

import { useInfiniteQuery } from "@tanstack/react-query";
import { ListChecks, Plus, Search } from "lucide-react";
import { useRouter, useSearchParams } from "next/navigation";
import { Suspense, useState } from "react";
import { JobsTable } from "@/components/jobs-table";
import { Button, Card, EmptyState, ErrorState, Field, Input, LoadingRows, PageHeader, Select, Textarea } from "@/components/ui";
import { STATES, stateEnum, stateName } from "@/lib/format";
import { useRpc, useRpcAction } from "@/lib/hooks";
import { useSession } from "@/lib/session";
import type { Job, Queue } from "@/lib/types";

interface Filters {
  queue: string;
  state: string;
  kind: string;
  idempotencyKey: string;
}

function EnqueueForm({ queues, onDone }: { queues: Queue[]; onDone: () => void }) {
  const router = useRouter();
  const [payloadError, setPayloadError] = useState<string | null>(null);
  const enqueue = useRpcAction<Record<string, unknown>, { job?: Job; deduplicated?: boolean }>("kairos.v1.JobService/Enqueue", [
    "kairos.v1.JobService",
    "kairos.v1.QueueService",
  ]);
  return (
    <Card title="Enqueue a job" className="mb-6">
      <form
        className="grid gap-4 lg:grid-cols-[1fr_1fr_2fr]"
        onSubmit={(e) => {
          e.preventDefault();
          const f = new FormData(e.currentTarget);
          let payload: unknown = {};
          const raw = String(f.get("payload") || "").trim();
          if (raw) {
            try {
              payload = JSON.parse(raw);
            } catch {
              setPayloadError("Payload must be a JSON object");
              return;
            }
          }
          setPayloadError(null);
          const key = String(f.get("key") || "").trim();
          enqueue.mutate(
            { queue: f.get("queue"), kind: f.get("kind"), payload, ...(key ? { idempotencyKey: key } : {}) },
            { onSuccess: (r) => (r.job ? router.push(`/jobs/${r.job.id}`) : onDone()) },
          );
        }}
      >
        <div className="space-y-4">
          <Field label="Queue">
            <Select name="queue" required>
              {queues
                .filter((q) => !q.system)
                .map((q) => (
                  <option key={q.id} value={q.name}>
                    {q.name}
                  </option>
                ))}
            </Select>
          </Field>
          <Field label="Kind">
            <Input name="kind" required placeholder="email.send" />
          </Field>
        </div>
        <Field label="Idempotency key" hint="Optional. Re-enqueueing with the same key returns the existing job.">
          <Input name="key" placeholder="order-1042-receipt" />
        </Field>
        <Field label="Payload (JSON)">
          <Textarea name="payload" rows={5} placeholder='{"to": "user@example.com"}' />
        </Field>
        <div className="flex flex-wrap items-center gap-2 lg:col-span-3">
          <Button type="submit" variant="primary" busy={enqueue.isPending}>
            Enqueue
          </Button>
          <Button type="button" variant="ghost" onClick={onDone}>
            Cancel
          </Button>
          {payloadError && <span className="text-sm text-critical-ink">{payloadError}</span>}
        </div>
        {enqueue.error ? (
          <div className="lg:col-span-3">
            <ErrorState error={enqueue.error} />
          </div>
        ) : null}
      </form>
    </Card>
  );
}

function JobsView() {
  const params = useSearchParams();
  const router = useRouter();
  const { call, can } = useSession();
  const [enqueueing, setEnqueueing] = useState(false);
  const [filters, setFilters] = useState<Filters>({
    queue: params.get("queue") ?? "",
    state: params.get("state") ?? "",
    kind: params.get("kind") ?? "",
    idempotencyKey: "",
  });
  const [lookup, setLookup] = useState("");
  const queues = useRpc<{ queues?: Queue[] }>("kairos.v1.QueueService/ListQueues", { pageSize: 200 });

  const body = {
    ...(filters.queue && { queue: filters.queue }),
    ...(filters.state && { state: stateEnum(filters.state) }),
    ...(filters.kind && { kind: filters.kind }),
    ...(filters.idempotencyKey && { idempotencyKey: filters.idempotencyKey }),
    pageSize: 50,
  };
  const jobs = useInfiniteQuery({
    queryKey: ["kairos.v1.JobService/ListJobs", "infinite", body],
    queryFn: ({ pageParam }) =>
      call<{ jobs?: Job[]; nextPageToken?: string }>("kairos.v1.JobService/ListJobs", { ...body, pageToken: pageParam }),
    initialPageParam: "",
    getNextPageParam: (last) => last.nextPageToken || undefined,
  });
  const list = jobs.data?.pages.flatMap((p) => p.jobs ?? []) ?? [];

  const set = (k: keyof Filters) => (e: React.ChangeEvent<HTMLInputElement | HTMLSelectElement>) =>
    setFilters((f) => ({ ...f, [k]: e.target.value }));

  return (
    <>
      <PageHeader
        title="Jobs"
        description="Search by queue, state, kind or idempotency key. Newest first, keyset-paginated."
        actions={
          <>
            <form
              className="flex items-center gap-2"
              onSubmit={(e) => {
                e.preventDefault();
                if (lookup.trim()) router.push(`/jobs/${lookup.trim()}`);
              }}
            >
              <Input
                aria-label="Open job by id"
                placeholder="Open job by id"
                value={lookup}
                onChange={(e) => setLookup(e.target.value)}
                className="w-64 font-mono text-xs"
              />
              <Button type="submit" aria-label="Open job">
                <Search className="size-4" />
              </Button>
            </form>
            {can("developer") && !enqueueing && (
              <Button variant="primary" onClick={() => setEnqueueing(true)}>
                <Plus className="size-4" /> Enqueue
              </Button>
            )}
          </>
        }
      />
      {enqueueing && <EnqueueForm queues={queues.data?.queues ?? []} onDone={() => setEnqueueing(false)} />}
      <Card className="mb-4" bodyClassName="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
        <Field label="Queue">
          <Select value={filters.queue} onChange={set("queue")}>
            <option value="">All queues</option>
            {(queues.data?.queues ?? []).map((q) => (
              <option key={q.id} value={q.name}>
                {q.name}
              </option>
            ))}
          </Select>
        </Field>
        <Field label="State">
          <Select value={filters.state} onChange={set("state")}>
            <option value="">Any state</option>
            {STATES.map((s) => (
              <option key={s} value={stateName(s)}>
                {stateName(s)}
              </option>
            ))}
          </Select>
        </Field>
        <Field label="Kind">
          <Input value={filters.kind} onChange={set("kind")} placeholder="email.send" />
        </Field>
        <Field label="Idempotency key">
          <Input value={filters.idempotencyKey} onChange={set("idempotencyKey")} placeholder="exact match" />
        </Field>
      </Card>
      <Card bodyClassName="pb-1">
        {jobs.isLoading ? (
          <LoadingRows rows={8} />
        ) : jobs.error ? (
          <ErrorState error={jobs.error} onRetry={() => void jobs.refetch()} />
        ) : list.length === 0 ? (
          <EmptyState title="No jobs match these filters" icon={ListChecks} />
        ) : (
          <>
            <JobsTable jobs={list} />
            <div className="flex items-center justify-between py-3 text-xs text-ink-3">
              <span className="tabular">{list.length} shown</span>
              {jobs.hasNextPage && (
                <Button size="sm" busy={jobs.isFetchingNextPage} onClick={() => void jobs.fetchNextPage()}>
                  Load more
                </Button>
              )}
            </div>
          </>
        )}
      </Card>
    </>
  );
}

export default function JobsPage() {
  return (
    <Suspense fallback={<LoadingRows rows={8} />}>
      <JobsView />
    </Suspense>
  );
}
