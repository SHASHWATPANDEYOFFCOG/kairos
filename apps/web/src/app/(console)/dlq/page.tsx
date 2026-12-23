"use client";

import { ChevronDown, ChevronRight, RotateCcw, Skull } from "lucide-react";
import { useMemo, useState } from "react";
import { JobsTable } from "@/components/jobs-table";
import { Button, Card, EmptyState, ErrorState, Field, LoadingRows, PageHeader, Select, Tag } from "@/components/ui";
import { ago } from "@/lib/format";
import { useRpc, useRpcAction } from "@/lib/hooks";
import { useSession } from "@/lib/session";
import type { Job, Queue } from "@/lib/types";

interface Group {
  fingerprint: string;
  kind: string;
  signature: string;
  jobs: Job[];
  last?: string;
}

interface ReplayReply {
  matched?: number;
  replayed?: number;
}

function GroupCard({ group, queue }: { group: Group; queue: string }) {
  const { can } = useSession();
  const [open, setOpen] = useState(false);
  const [preview, setPreview] = useState<number | null>(null);
  const replay = useRpcAction<Record<string, unknown>, ReplayReply>("kairos.v1.JobService/ReplayDeadJobs", [
    "kairos.v1.JobService",
    "kairos.v1.QueueService",
  ]);
  const body = { fingerprint: group.fingerprint, kind: group.kind, ...(queue && { queue }) };

  return (
    <Card bodyClassName="p-0">
      <div className="flex flex-wrap items-start gap-3 p-4">
        <button
          type="button"
          onClick={() => setOpen((o) => !o)}
          aria-expanded={open}
          className="mt-0.5 text-ink-3 hover:text-ink"
          aria-label={open ? "Collapse group" : "Expand group"}
        >
          {open ? <ChevronDown className="size-4" /> : <ChevronRight className="size-4" />}
        </button>
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            <span className="font-mono text-sm text-ink">{group.kind}</span>
            <Tag>{group.jobs.length} dead</Tag>
            <span className="text-xs text-ink-3">last {ago(group.last)}</span>
          </div>
          <p className="mt-1 break-words font-mono text-xs text-ink-2">{group.signature || "(no error message)"}</p>
          <p className="mt-1 font-mono text-[11px] text-ink-3">fingerprint {group.fingerprint.slice(0, 16)}</p>
        </div>
        {can("operator") && (
          <div className="flex flex-wrap items-center gap-2">
            {preview === null ? (
              <Button
                size="sm"
                busy={replay.isPending}
                onClick={() => replay.mutate({ ...body, dryRun: true }, { onSuccess: (r) => setPreview(r.matched ?? 0) })}
              >
                <RotateCcw className="size-3.5" /> Replay…
              </Button>
            ) : (
              <>
                <span className="text-xs text-ink-2">
                  Replays <span className="tabular text-ink">{preview}</span> job{preview === 1 ? "" : "s"}
                </span>
                <Button
                  size="sm"
                  variant="primary"
                  busy={replay.isPending}
                  onClick={() => replay.mutate(body, { onSuccess: () => setPreview(null) })}
                >
                  Confirm
                </Button>
                <Button size="sm" variant="ghost" onClick={() => setPreview(null)}>
                  Cancel
                </Button>
              </>
            )}
          </div>
        )}
      </div>
      {replay.error ? (
        <div className="px-4 pb-4">
          <ErrorState error={replay.error} />
        </div>
      ) : null}
      {open && (
        <div className="border-t border-line px-4 pb-1">
          <JobsTable jobs={group.jobs} showError />
        </div>
      )}
    </Card>
  );
}

export default function DlqPage() {
  const [queue, setQueue] = useState("");
  const queues = useRpc<{ queues?: Queue[] }>("kairos.v1.QueueService/ListQueues", { pageSize: 200 });
  const dead = useRpc<{ jobs?: Job[] }>("kairos.v1.JobService/ListDeadJobs", { pageSize: 200, ...(queue && { queue }) }, { live: true });

  const groups = useMemo(() => {
    const m = new Map<string, Group>();
    for (const j of dead.data?.jobs ?? []) {
      const key = j.fingerprint ?? j.id;
      const g = m.get(key) ?? { fingerprint: key, kind: j.kind, signature: j.errorSignature ?? "", jobs: [] };
      g.jobs.push(j);
      const t = j.finishedAt ?? j.createdAt;
      if (t && (!g.last || t > g.last)) g.last = t;
      m.set(key, g);
    }
    return [...m.values()].sort((a, b) => b.jobs.length - a.jobs.length);
  }, [dead.data]);

  return (
    <>
      <PageHeader
        title="Dead letters"
        description="Jobs that exhausted their attempts, grouped by failure fingerprint. Replay shows a dry-run count before it runs."
        actions={
          <div className="w-56">
            <Field label="Queue">
              <Select value={queue} onChange={(e) => setQueue(e.target.value)}>
                <option value="">All queues</option>
                {(queues.data?.queues ?? []).map((q) => (
                  <option key={q.id} value={q.name}>
                    {q.name}
                  </option>
                ))}
              </Select>
            </Field>
          </div>
        }
      />
      {dead.isLoading ? (
        <LoadingRows rows={4} />
      ) : dead.error ? (
        <ErrorState error={dead.error} onRetry={() => void dead.refetch()} />
      ) : groups.length === 0 ? (
        <Card>
          <EmptyState title="No dead jobs" icon={Skull}>
            Jobs land here after their final attempt fails.
          </EmptyState>
        </Card>
      ) : (
        <div className="space-y-3">
          {groups.map((g) => (
            <GroupCard key={g.fingerprint} group={g} queue={queue} />
          ))}
        </div>
      )}
    </>
  );
}
