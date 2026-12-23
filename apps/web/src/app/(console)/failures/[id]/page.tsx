"use client";

import { ArrowLeft, BookOpen, Plus, StickyNote } from "lucide-react";
import Link from "next/link";
import { useParams } from "next/navigation";
import { useState } from "react";
import { RichText } from "@/components/rich-text";
import { Button, Card, Dl, EmptyState, ErrorState, Field, Input, LoadingRows, PageHeader, Tag, Textarea } from "@/components/ui";
import { ago, fmtInt, fmtTime, num } from "@/lib/format";
import { useRpc, useRpcAction } from "@/lib/hooks";
import { useSession } from "@/lib/session";
import type { FailureGroup, IncidentNote, SearchHit, Triage } from "@/lib/types";
import { DailyBars } from "../sparkline";

interface Detail {
  group?: FailureGroup;
  similar?: { group: FailureGroup; similarity: number }[];
  notes?: IncidentNote[];
  runbooks?: SearchHit[];
  latestTriage?: Triage;
}

function NoteForm({ fingerprintId, onDone }: { fingerprintId: string; onDone: () => void }) {
  const create = useRpcAction<Record<string, string>>("kairos.v1.AiService/CreateIncidentNote", ["kairos.v1.AiService"]);
  const [title, setTitle] = useState("");
  const [body, setBody] = useState("");
  const [resolution, setResolution] = useState("");
  return (
    <form
      className="space-y-3"
      onSubmit={(e) => {
        e.preventDefault();
        create.mutate({ fingerprintId, title, body, resolution }, { onSuccess: onDone });
      }}
    >
      <Field label="Title">
        <Input value={title} onChange={(e) => setTitle(e.target.value)} required maxLength={200} placeholder="Card processor maintenance window" />
      </Field>
      <Field label="What happened">
        <Textarea value={body} onChange={(e) => setBody(e.target.value)} required rows={4} className="font-sans text-sm" />
      </Field>
      <Field label="Resolution" hint="Future triages of this failure will cite it.">
        <Textarea value={resolution} onChange={(e) => setResolution(e.target.value)} rows={2} className="font-sans text-sm" />
      </Field>
      <div className="flex gap-2">
        <Button type="submit" variant="primary" busy={create.isPending}>
          Save note
        </Button>
        <Button type="button" variant="ghost" onClick={onDone}>
          Cancel
        </Button>
      </div>
      {create.error ? <ErrorState error={create.error} /> : null}
    </form>
  );
}

export default function FailureGroupPage() {
  const { id } = useParams<{ id: string }>();
  const { can } = useSession();
  const q = useRpc<Detail>("kairos.v1.AiService/GetFailureGroup", { id });
  const [adding, setAdding] = useState(false);
  const d = q.data;
  const g = d?.group;
  const counts = (g?.dailyCounts ?? []).map(num);

  return (
    <>
      <Link href="/failures" className="mb-3 inline-flex items-center gap-1 text-xs text-ink-2 hover:text-ink">
        <ArrowLeft className="size-3.5" aria-hidden /> Failure groups
      </Link>
      {q.isLoading ? (
        <LoadingRows rows={6} />
      ) : q.error ? (
        <ErrorState error={q.error} onRetry={() => q.refetch()} />
      ) : g ? (
        <>
          <PageHeader title={`${g.kind} on ${g.queue}`} description={<span className="font-mono text-xs">{g.signature}</span>} />
          <div className="grid gap-6 lg:grid-cols-3">
            <div className="space-y-6 lg:col-span-2">
              <Card title="Latest triage">
                {d?.latestTriage ? (
                  <div className="space-y-3">
                    <RichText text={d.latestTriage.summary} citations={d.latestTriage.citations} />
                    <RichText text={d.latestTriage.suspectedCause} citations={d.latestTriage.citations} />
                    <p className="text-xs text-ink-3">
                      {d.latestTriage.confidence} confidence · <Link className="text-accent hover:underline" href={`/jobs/${d.latestTriage.jobId}`}>job</Link> · {ago(d.latestTriage.createdAt)}
                    </p>
                  </div>
                ) : (
                  <p className="text-sm text-ink-2">No triage yet.</p>
                )}
              </Card>
              <Card
                title="Incident notes"
                actions={
                  can("developer") &&
                  !adding && (
                    <Button size="sm" onClick={() => setAdding(true)}>
                      <Plus className="size-3.5" aria-hidden /> Add note
                    </Button>
                  )
                }
              >
                {adding && (
                  <div className="mb-4">
                    <NoteForm fingerprintId={g.id} onDone={() => setAdding(false)} />
                  </div>
                )}
                {(d?.notes ?? []).length === 0 && !adding ? (
                  <EmptyState title="No notes for this failure" icon={StickyNote}>
                    Write down what caused it and how it was fixed. Notes become evidence for future triages.
                  </EmptyState>
                ) : (
                  <ul className="space-y-4">
                    {d?.notes?.map((n) => (
                      <li key={n.id} className="rounded-md border border-line p-3">
                        <p className="text-sm font-medium text-ink">{n.title}</p>
                        <p className="mt-1 whitespace-pre-line text-sm text-ink-2">{n.body}</p>
                        {n.resolution && <p className="mt-2 text-sm text-ink"><span className="text-ink-3">Resolution: </span>{n.resolution}</p>}
                        <p className="mt-2 text-xs text-ink-3">{fmtTime(n.createdAt)}</p>
                      </li>
                    ))}
                  </ul>
                )}
              </Card>
            </div>
            <div className="space-y-6">
              <Card title="Overview">
                <Dl
                  items={[
                    ["Occurrences", <span key="o" className="tabular">{fmtInt(g.occurrences)}</span>],
                    ["First seen", fmtTime(g.firstSeenAt)],
                    ["Last seen", ago(g.lastSeenAt)],
                    ["Sample job", <Link key="s" className="font-mono text-xs text-accent hover:underline" href={`/jobs/${g.sampleJobId}`}>{g.sampleJobId.slice(-12)}</Link>],
                  ]}
                />
                <div className="mt-4">
                  <p className="mb-1 text-xs text-ink-3">Triaged per day, last 14 days</p>
                  <DailyBars counts={counts} label={`${counts.reduce((a, b) => a + b, 0)} in the last 14 days`} />
                </div>
              </Card>
              <Card title="Similar failures">
                {(d?.similar ?? []).length === 0 ? (
                  <p className="text-sm text-ink-2">Nothing similar yet.</p>
                ) : (
                  <ul className="space-y-3">
                    {d?.similar?.map((s) => (
                      <li key={s.group.id}>
                        <Link href={`/failures/${s.group.id}`} className="block truncate font-mono text-xs text-ink hover:text-accent" title={s.group.signature}>
                          {s.group.signature}
                        </Link>
                        <p className="text-xs text-ink-3">
                          {s.group.kind} · {s.group.queue} · <span className="tabular">{((s.similarity ?? 0) * 100).toFixed(0)}% similar</span>
                        </p>
                      </li>
                    ))}
                  </ul>
                )}
              </Card>
              <Card title="Relevant runbooks">
                {(d?.runbooks ?? []).length === 0 ? (
                  <p className="text-sm text-ink-2">No matching runbooks.</p>
                ) : (
                  <ul className="space-y-3">
                    {d?.runbooks?.map((h) => (
                      <li key={h.chunkId}>
                        <Link href={`/knowledge?doc=${h.documentId}`} className="inline-flex items-center gap-1.5 text-sm text-ink hover:text-accent">
                          <BookOpen className="size-3.5 text-ink-3" aria-hidden /> {h.title}
                        </Link>
                        {h.headingPath && <p className="text-xs text-ink-3">{h.headingPath}</p>}
                        <Tag>{h.sourceType}</Tag>
                      </li>
                    ))}
                  </ul>
                )}
              </Card>
            </div>
          </div>
        </>
      ) : null}
    </>
  );
}
