"use client";

import { ArrowLeft, Ban } from "lucide-react";
import Link from "next/link";
import { useParams } from "next/navigation";
import { DagView } from "@/components/dag-view";
import { JsonViewer } from "@/components/json-viewer";
import { RunStateBadge } from "@/components/state-badge";
import { Button, Card, CopyId, Dl, ErrorState, PageHeader, Skeleton } from "@/components/ui";
import { ago, fmtTime, stateName } from "@/lib/format";
import { useRpc, useRpcAction } from "@/lib/hooks";
import { useSession } from "@/lib/session";
import type { WorkflowRun } from "@/lib/types";

export default function RunPage() {
  const { id } = useParams<{ id: string }>();
  const { can } = useSession();
  const run = useRpc<{ run?: WorkflowRun }>("kairos.v1.WorkflowService/GetWorkflowRun", { id }, { live: true });
  const cancel = useRpcAction<{ id: string }>("kairos.v1.WorkflowService/CancelWorkflowRun", ["kairos.v1.WorkflowService"]);
  const r = run.data?.run;
  const nodes = r?.nodes ?? [];
  const counts = nodes.reduce<Record<string, number>>((m, n) => {
    const s = stateName(n.state);
    m[s] = (m[s] ?? 0) + 1;
    return m;
  }, {});

  return (
    <>
      <Link href="/workflows" className="mb-3 inline-flex items-center gap-1 text-sm text-ink-2 hover:text-ink">
        <ArrowLeft className="size-4" /> Workflows
      </Link>
      {run.error ? (
        <ErrorState error={run.error} onRetry={() => void run.refetch()} />
      ) : !r ? (
        <Skeleton className="h-80" />
      ) : (
        <>
          <PageHeader
            title={r.workflowName ?? "Workflow run"}
            description={
              <span className="flex flex-wrap items-center gap-3">
                <RunStateBadge state={r.state} />
                <CopyId value={r.id} />
              </span>
            }
            actions={
              can("developer") && r.state === "running" ? (
                <Button variant="danger" busy={cancel.isPending} onClick={() => cancel.mutate({ id: r.id })}>
                  <Ban className="size-4" /> Cancel run
                </Button>
              ) : null
            }
          />
          {cancel.error ? (
            <div className="mb-4">
              <ErrorState error={cancel.error} />
            </div>
          ) : null}
          <Card title="Graph">
            <DagView nodes={nodes} />
            <p className="mt-3 text-xs text-ink-3">
              {Object.entries(counts)
                .map(([s, n]) => `${n} ${s}`)
                .join(" · ")}
              {" · "}Skipped nodes are hatched; branch conditions label their edges.
            </p>
          </Card>
          <div className="mt-6 grid gap-6 lg:grid-cols-2">
            <Card title="Run">
              <Dl
                items={[
                  ["Failure policy", r.failurePolicy ?? "—"],
                  ["Started", `${fmtTime(r.startedAt)} (${ago(r.startedAt)})`],
                  ["Finished", fmtTime(r.finishedAt)],
                  ["Nodes", nodes.length],
                ]}
              />
            </Card>
            <Card title="Input">
              <JsonViewer value={r.input} empty="No input" />
            </Card>
          </div>
        </>
      )}
    </>
  );
}
