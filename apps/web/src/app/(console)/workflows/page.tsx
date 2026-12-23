"use client";

import { GitBranch, Play } from "lucide-react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { useState } from "react";
import { RunStateBadge } from "@/components/state-badge";
import { Button, Card, EmptyState, ErrorState, Field, LoadingRows, PageHeader, Select, Table, Td, Textarea, Th } from "@/components/ui";
import { ago, shortId } from "@/lib/format";
import { useRpc, useRpcAction } from "@/lib/hooks";
import { useSession } from "@/lib/session";
import type { Workflow, WorkflowRun } from "@/lib/types";

function nodeCount(w: Workflow): number {
  return w.topoOrder?.length ?? 0;
}

function StartRun({ workflow, onDone }: { workflow: Workflow; onDone: () => void }) {
  const router = useRouter();
  const [inputError, setInputError] = useState<string | null>(null);
  const start = useRpcAction<Record<string, unknown>, { run?: WorkflowRun }>("kairos.v1.WorkflowService/StartWorkflow", [
    "kairos.v1.WorkflowService",
  ]);
  return (
    <form
      className="mt-3 grid gap-3 rounded-md border border-line bg-sunken p-3 sm:grid-cols-[1fr_200px]"
      onSubmit={(e) => {
        e.preventDefault();
        const f = new FormData(e.currentTarget);
        let input: unknown = {};
        const raw = String(f.get("input") || "").trim();
        if (raw) {
          try {
            input = JSON.parse(raw);
          } catch {
            setInputError("Input must be a JSON object");
            return;
          }
        }
        setInputError(null);
        start.mutate(
          { name: workflow.name, version: workflow.version, input, failurePolicy: f.get("policy") },
          { onSuccess: (r) => (r.run ? router.push(`/workflows/runs/${r.run.id}`) : onDone()) },
        );
      }}
    >
      <Field label="Input (JSON)">
        <Textarea name="input" rows={3} placeholder="{}" />
      </Field>
      <div className="space-y-3">
        <Field label="Failure policy">
          <Select name="policy" defaultValue="fail_fast">
            <option value="fail_fast">fail_fast</option>
            <option value="continue">continue</option>
          </Select>
        </Field>
        <div className="flex gap-2">
          <Button type="submit" size="sm" variant="primary" busy={start.isPending}>
            Start run
          </Button>
          <Button type="button" size="sm" variant="ghost" onClick={onDone}>
            Cancel
          </Button>
        </div>
      </div>
      {(inputError || start.error) && (
        <div className="sm:col-span-2">
          {inputError ? <p className="text-sm text-critical-ink">{inputError}</p> : <ErrorState error={start.error} />}
        </div>
      )}
    </form>
  );
}

function WorkflowItem({ w }: { w: Workflow }) {
  const { can } = useSession();
  const [starting, setStarting] = useState(false);
  return (
    <li className="py-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <p className="font-mono text-sm text-ink">
            {w.name} <span className="text-ink-3">v{w.version ?? 1}</span>
          </p>
          <p className="text-xs text-ink-3">
            {nodeCount(w)} nodes · registered {ago(w.createdAt)}
          </p>
        </div>
        {can("developer") && !starting && (
          <Button size="sm" onClick={() => setStarting(true)}>
            <Play className="size-3.5" /> Start
          </Button>
        )}
      </div>
      {(w.topoOrder ?? []).length > 0 && (
        <p className="mt-1.5 truncate font-mono text-[11px] text-ink-3">{(w.topoOrder ?? []).join(" → ")}</p>
      )}
      {starting && <StartRun workflow={w} onDone={() => setStarting(false)} />}
    </li>
  );
}

export default function WorkflowsPage() {
  const workflows = useRpc<{ workflows?: Workflow[] }>("kairos.v1.WorkflowService/ListWorkflows");
  const runs = useRpc<{ runs?: WorkflowRun[] }>("kairos.v1.WorkflowService/ListRuns", { pageSize: 50 }, { live: true });
  const defs = workflows.data?.workflows ?? [];
  const runList = runs.data?.runs ?? [];

  return (
    <>
      <PageHeader
        title="Workflows"
        description="DAG definitions with task, sleep and branch nodes, and their runs. Register definitions from an SDK."
      />
      <div className="grid gap-6 xl:grid-cols-[400px_minmax(0,1fr)]">
        <Card title="Definitions">
          {workflows.isLoading ? (
            <LoadingRows rows={3} />
          ) : workflows.error ? (
            <ErrorState error={workflows.error} />
          ) : defs.length === 0 ? (
            <EmptyState title="No workflows registered" icon={GitBranch}>
              Call <code className="font-mono text-xs">RegisterWorkflow</code> with a definition, for example from{" "}
              <code className="font-mono text-xs">examples/</code>.
            </EmptyState>
          ) : (
            <ul className="-my-3 divide-y divide-line/60">
              {defs.map((w) => (
                <WorkflowItem key={w.id} w={w} />
              ))}
            </ul>
          )}
        </Card>
        <Card title="Recent runs" bodyClassName="pb-1">
          {runs.isLoading ? (
            <LoadingRows />
          ) : runs.error ? (
            <ErrorState error={runs.error} />
          ) : runList.length === 0 ? (
            <EmptyState title="No runs yet" />
          ) : (
            <Table>
              <thead>
                <tr>
                  <Th>Run</Th>
                  <Th>Workflow</Th>
                  <Th>State</Th>
                  <Th>Policy</Th>
                  <Th>Started</Th>
                </tr>
              </thead>
              <tbody>
                {runList.map((r) => (
                  <tr key={r.id} className="hover:bg-raised/40">
                    <Td>
                      <Link href={`/workflows/runs/${r.id}`} className="font-mono text-xs text-ink hover:text-accent" title={r.id}>
                        …{shortId(r.id, 12)}
                      </Link>
                    </Td>
                    <Td className="font-mono text-xs text-ink-2">{r.workflowName}</Td>
                    <Td>
                      <RunStateBadge state={r.state} />
                    </Td>
                    <Td className="text-xs text-ink-2">{r.failurePolicy}</Td>
                    <Td className="text-xs text-ink-2">{ago(r.startedAt)}</Td>
                  </tr>
                ))}
              </tbody>
            </Table>
          )}
        </Card>
      </div>
    </>
  );
}
