"use client";

import { AlertTriangle, CalendarClock, Pause, Play, Plus, Trash2 } from "lucide-react";
import { useEffect, useState } from "react";
import { DraftSchedule } from "@/components/draft-schedule";
import { Button, Card, EmptyState, ErrorState, Field, Input, LoadingRows, PageHeader, Select, Table, Tag, Td, Textarea, Th } from "@/components/ui";
import { ago, fmtTime } from "@/lib/format";
import { useRpc, useRpcAction } from "@/lib/hooks";
import { useSession } from "@/lib/session";
import type { Queue, Schedule } from "@/lib/types";

interface Preview {
  nextFires?: string[];
  wallTimes?: string[];
  dstWarnings?: string[];
}

const viewerZone = typeof Intl !== "undefined" ? Intl.DateTimeFormat().resolvedOptions().timeZone : "UTC";

function useDebounced<T>(value: T, ms = 300): T {
  const [v, setV] = useState(value);
  useEffect(() => {
    const id = setTimeout(() => setV(value), ms);
    return () => clearTimeout(id);
  }, [value, ms]);
  return v;
}

function CronPreview({ expr, zone }: { expr: string; zone: string }) {
  const e = useDebounced(expr);
  const z = useDebounced(zone);
  const preview = useRpc<Preview>("kairos.v1.CronService/PreviewSchedule", { cronExpr: e, timezone: z, count: 8 }, { enabled: e.trim().length > 0 });
  if (!e.trim()) return <p className="text-sm text-ink-3">Type an expression to see its next fire times.</p>;
  if (preview.isLoading) return <LoadingRows rows={3} />;
  if (preview.error) return <ErrorState error={preview.error} />;
  const p = preview.data;
  return (
    <div>
      {(p?.dstWarnings ?? []).map((w) => (
        <p key={w} className="mb-2 flex items-start gap-2 rounded-md border border-[#6b5313] bg-[#261f0c] p-2 text-xs text-warning">
          <AlertTriangle className="mt-0.5 size-3.5 shrink-0" /> {w}
        </p>
      ))}
      <ol className="space-y-1 text-sm">
        {(p?.nextFires ?? []).map((t, i) => (
          <li key={t} className="flex flex-wrap justify-between gap-2 font-mono text-xs">
            <span className="text-ink">{p?.wallTimes?.[i] ?? fmtTime(t, z)}</span>
            {/* The viewer's own clock, only when it differs from the schedule's zone. */}
            {fmtTime(t, viewerZone) !== fmtTime(t, z) && (
              <span className="text-ink-3">
                {fmtTime(t, viewerZone)} {viewerZone}
              </span>
            )}
          </li>
        ))}
      </ol>
    </div>
  );
}

function CreateSchedule({ queues, onDone }: { queues: Queue[]; onDone: () => void }) {
  const [expr, setExpr] = useState("*/15 * * * *");
  const [zone, setZone] = useState(viewerZone);
  const [misfire, setMisfire] = useState("fire_once");
  const [payloadError, setPayloadError] = useState<string | null>(null);
  const create = useRpcAction<Record<string, unknown>>("kairos.v1.CronService/CreateSchedule", ["kairos.v1.CronService"]);

  return (
    <Card title="New schedule" className="mb-6">
      <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_360px]">
        <form
          className="grid content-start gap-4 sm:grid-cols-2"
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
            create.mutate(
              {
                name: f.get("name"),
                queue: f.get("queue"),
                cronExpr: expr,
                timezone: zone,
                misfirePolicy: misfire,
                jobTemplate: { kind: f.get("kind"), payload },
              },
              { onSuccess: onDone },
            );
          }}
        >
          <Field label="Name">
            <Input name="name" required placeholder="nightly-settlement" />
          </Field>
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
          <Field label="Cron expression" hint="5 fields or a macro such as @daily. Minimum interval 1 minute.">
            <Input value={expr} onChange={(e) => setExpr(e.target.value)} required className="font-mono" />
          </Field>
          <Field label="Time zone" hint="IANA name, e.g. Asia/Kolkata">
            <Input value={zone} onChange={(e) => setZone(e.target.value)} required className="font-mono" />
          </Field>
          <Field label="Misfire policy" hint="What happens to fires missed while no node owned the schedule.">
            <Select value={misfire} onChange={(e) => setMisfire(e.target.value)}>
              <option value="skip">skip</option>
              <option value="fire_once">fire_once</option>
              <option value="fire_all">fire_all (latest 100)</option>
            </Select>
          </Field>
          <Field label="Job kind">
            <Input name="kind" required placeholder="settlement.run" />
          </Field>
          <div className="sm:col-span-2">
            <Field label="Job payload (JSON)">
              <Textarea name="payload" rows={3} placeholder="{}" />
            </Field>
          </div>
          <div className="flex flex-wrap items-center gap-2 sm:col-span-2">
            <Button type="submit" variant="primary" busy={create.isPending}>
              Create schedule
            </Button>
            <Button type="button" variant="ghost" onClick={onDone}>
              Cancel
            </Button>
            {payloadError && <span className="text-sm text-critical-ink">{payloadError}</span>}
          </div>
          {create.error ? (
            <div className="sm:col-span-2">
              <ErrorState error={create.error} />
            </div>
          ) : null}
        </form>
        <div className="space-y-4">
          <DraftSchedule
            zone={zone}
            onApply={(d) => {
              setExpr(d.cronExpr);
              if (d.timezone) setZone(d.timezone);
              if (d.misfirePolicy) setMisfire(d.misfirePolicy);
            }}
          />
          <div className="rounded-md border border-line bg-sunken p-4">
            <p className="mb-3 text-xs font-medium text-ink-2">Next fires</p>
            <CronPreview expr={expr} zone={zone} />
          </div>
        </div>
      </div>
    </Card>
  );
}

function ScheduleRow({ s }: { s: Schedule }) {
  const { can } = useSession();
  const update = useRpcAction<Record<string, unknown>>("kairos.v1.CronService/UpdateSchedule", ["kairos.v1.CronService"]);
  const del = useRpcAction<{ name: string }>("kairos.v1.CronService/DeleteSchedule", ["kairos.v1.CronService"]);
  const [confirm, setConfirm] = useState(false);
  return (
    <tr className="hover:bg-raised/40">
      <Td>
        <div className="flex items-center gap-2">
          <span className="text-sm text-ink">{s.name}</span>
          {s.paused && <Tag tone="warning">paused</Tag>}
        </div>
        <p className="font-mono text-xs text-ink-3">
          {s.queue} · {s.jobTemplate?.kind}
        </p>
      </Td>
      <Td className="font-mono text-xs text-ink">{s.cronExpr}</Td>
      <Td className="font-mono text-xs text-ink-2">{s.timezone || "UTC"}</Td>
      <Td className="text-xs">
        {s.paused ? (
          <span className="text-ink-3">—</span>
        ) : (
          <>
            <p className="font-mono text-ink">{fmtTime(s.nextFireAt, s.timezone || "UTC")}</p>
            <p className="text-ink-3">
              {ago(s.nextFireAt)} · {fmtTime(s.nextFireAt, viewerZone)} local
            </p>
          </>
        )}
      </Td>
      <Td className="text-xs text-ink-2">{s.misfirePolicy}</Td>
      <Td className="text-right">
        {can("developer") && (
          <div className="flex justify-end gap-1">
            <Button size="sm" variant="ghost" busy={update.isPending} onClick={() => update.mutate({ name: s.name, paused: !s.paused })}>
              {s.paused ? <Play className="size-3.5" /> : <Pause className="size-3.5" />}
              {s.paused ? "Resume" : "Pause"}
            </Button>
            {confirm ? (
              <Button size="sm" variant="danger" busy={del.isPending} onClick={() => del.mutate({ name: s.name })}>
                Confirm delete
              </Button>
            ) : (
              <Button size="sm" variant="ghost" onClick={() => setConfirm(true)} aria-label={`Delete ${s.name}`}>
                <Trash2 className="size-3.5" />
              </Button>
            )}
          </div>
        )}
      </Td>
    </tr>
  );
}

export default function CronPage() {
  const { can } = useSession();
  const [creating, setCreating] = useState(false);
  const schedules = useRpc<{ schedules?: Schedule[] }>("kairos.v1.CronService/ListSchedules", {}, { live: true });
  const queues = useRpc<{ queues?: Queue[] }>("kairos.v1.QueueService/ListQueues", { pageSize: 200 });
  const list = schedules.data?.schedules ?? [];
  return (
    <>
      <PageHeader
        title="Schedules"
        description={`Exactly-once cron with DST-aware fire times. Times shown in each schedule's zone and in yours (${viewerZone}).`}
        actions={
          can("developer") && !creating ? (
            <Button variant="primary" onClick={() => setCreating(true)}>
              <Plus className="size-4" /> New schedule
            </Button>
          ) : null
        }
      />
      {creating && <CreateSchedule queues={queues.data?.queues ?? []} onDone={() => setCreating(false)} />}
      <Card bodyClassName="pb-1">
        {schedules.isLoading ? (
          <LoadingRows />
        ) : schedules.error ? (
          <ErrorState error={schedules.error} onRetry={() => void schedules.refetch()} />
        ) : list.length === 0 ? (
          <EmptyState title="No schedules" icon={CalendarClock}>
            A schedule enqueues one job per fire time, exactly once, even across failovers.
          </EmptyState>
        ) : (
          <Table>
            <thead>
              <tr>
                <Th>Schedule</Th>
                <Th>Expression</Th>
                <Th>Zone</Th>
                <Th>Next fire</Th>
                <Th>Misfire</Th>
                <Th>
                  <span className="sr-only">Actions</span>
                </Th>
              </tr>
            </thead>
            <tbody>
              {list.map((s) => (
                <ScheduleRow key={s.id} s={s} />
              ))}
            </tbody>
          </Table>
        )}
      </Card>
    </>
  );
}
