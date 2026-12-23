"use client";

import { BookOpen, Globe, Search, Upload } from "lucide-react";
import { useSearchParams } from "next/navigation";
import { Suspense, useState } from "react";
import { Button, Card, cx, EmptyState, ErrorState, Field, Input, LoadingRows, PageHeader, Tag, Textarea } from "@/components/ui";
import { ago, plainSnippet } from "@/lib/format";
import { useRpc, useRpcAction } from "@/lib/hooks";
import { useSession } from "@/lib/session";
import type { KnowledgeDocument, SearchHit } from "@/lib/types";

const SOURCES = [
  ["runbook", "Runbooks"],
  ["adr", "Decisions"],
  ["doc", "Your docs"],
  ["incident_note", "Incident notes"],
] as const;

function Rank({ label, rank }: { label: string; rank?: number }) {
  return (
    <span className={cx("tabular", rank ? "text-ink-2" : "text-ink-3")} title={rank ? `${label} rank ${rank} of the top 50` : `Not in the ${label} top 50`}>
      {label} {rank ? `#${rank}` : "—"}
    </span>
  );
}

function Upload_({ onDone }: { onDone: () => void }) {
  const up = useRpcAction<Record<string, string>, { unchanged?: boolean }>("kairos.v1.AiService/UpsertDocument", ["kairos.v1.AiService"]);
  const [title, setTitle] = useState("");
  const [ref, setRef] = useState("");
  const [md, setMd] = useState("");
  return (
    <form
      className="space-y-3"
      onSubmit={(e) => {
        e.preventDefault();
        up.mutate({ title, sourceRef: ref || `docs/${title.toLowerCase().replace(/[^a-z0-9]+/g, "-")}.md`, markdown: md }, { onSuccess: onDone });
      }}
    >
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label="Title">
          <Input value={title} onChange={(e) => setTitle(e.target.value)} required maxLength={200} placeholder="Payments gateway runbook" />
        </Field>
        <Field label="Key" hint="Uploading again with the same key replaces the document.">
          <Input value={ref} onChange={(e) => setRef(e.target.value)} maxLength={200} placeholder="runbooks/payments-gateway.md" />
        </Field>
      </div>
      <Field label="Markdown" hint="Up to 200 KB. Split by headings into ~400-token chunks.">
        <Textarea
          value={md}
          onChange={(e) => setMd(e.target.value)}
          rows={8}
          required
          onDrop={(e) => {
            const f = e.dataTransfer.files[0];
            if (!f) return;
            e.preventDefault();
            void f.text().then((t) => {
              setMd(t);
              if (!title) setTitle(f.name.replace(/\.md$/, ""));
              if (!ref) setRef(f.name);
            });
          }}
          placeholder="# Payments gateway&#10;&#10;Drop a .md file here or paste Markdown."
        />
      </Field>
      <div className="flex gap-2">
        <Button type="submit" variant="primary" busy={up.isPending}>
          Index document
        </Button>
        <Button type="button" variant="ghost" onClick={onDone}>
          Cancel
        </Button>
      </div>
      {up.error ? <ErrorState error={up.error} /> : null}
    </form>
  );
}

function KnowledgeInner() {
  const { can } = useSession();
  const focus = useSearchParams().get("doc");
  const [query, setQuery] = useState("");
  const [submitted, setSubmitted] = useState("");
  const [sources, setSources] = useState<string[]>([]);
  const [uploading, setUploading] = useState(false);
  const search = useRpc<{ hits?: SearchHit[]; embedModel?: string }>(
    "kairos.v1.AiService/SearchKnowledge",
    { query: submitted, sources, limit: 10 },
    { enabled: !!submitted },
  );
  const docs = useRpc<{ documents?: KnowledgeDocument[] }>("kairos.v1.AiService/ListDocuments");

  return (
    <>
      <PageHeader
        title="Knowledge"
        description="Runbooks and design decisions ship with Kairos; add your own documents and incident notes. Search fuses vector and full-text ranking."
        actions={
          can("developer") &&
          !uploading && (
            <Button onClick={() => setUploading(true)}>
              <Upload className="size-4" aria-hidden /> Add document
            </Button>
          )
        }
      />
      {uploading && (
        <Card title="Add document" className="mb-6">
          <Upload_ onDone={() => setUploading(false)} />
        </Card>
      )}
      <div className="grid gap-6 lg:grid-cols-[1fr_20rem]">
        <Card>
          <form
            className="flex gap-2"
            onSubmit={(e) => {
              e.preventDefault();
              setSubmitted(query.trim());
            }}
          >
            <Input value={query} onChange={(e) => setQuery(e.target.value)} placeholder="jobs stuck in ready while workers are idle" aria-label="Search" maxLength={500} />
            <Button type="submit" variant="primary" disabled={!query.trim()}>
              <Search className="size-4" aria-hidden /> Search
            </Button>
          </form>
          <div className="mt-3 flex flex-wrap gap-1.5" role="group" aria-label="Sources">
            {SOURCES.map(([v, label]) => {
              const on = sources.includes(v);
              return (
                <button
                  key={v}
                  type="button"
                  aria-pressed={on}
                  onClick={() => setSources((s) => (on ? s.filter((x) => x !== v) : [...s, v]))}
                  className={cx("rounded-full border px-2.5 py-0.5 text-xs", on ? "border-accent bg-accent-soft text-ink" : "border-line text-ink-2 hover:text-ink")}
                >
                  {label}
                </button>
              );
            })}
          </div>
          <div className="mt-4">
            {!submitted ? (
              <EmptyState title="Search runbooks, decisions, docs and incident notes" icon={BookOpen} />
            ) : search.isLoading ? (
              <LoadingRows rows={4} />
            ) : search.error ? (
              <ErrorState error={search.error} onRetry={() => search.refetch()} />
            ) : (search.data?.hits ?? []).length === 0 ? (
              <EmptyState title="No matches" icon={Search} />
            ) : (
              <ol className="space-y-3">
                {search.data?.hits?.map((h) => (
                  <li key={h.chunkId} className="rounded-md border border-line p-3">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="text-sm font-medium text-ink">{h.title}</span>
                      {h.headingPath && <span className="text-xs text-ink-3">› {h.headingPath}</span>}
                      <Tag>{h.sourceType.replace("_", " ")}</Tag>
                    </div>
                    <p className="mt-1.5 text-sm leading-relaxed text-ink-2">{plainSnippet(h.snippet)}</p>
                    <p className="mt-2 flex gap-3 font-mono text-[11px]">
                      <Rank label="vector" rank={h.vectorRank} />
                      <Rank label="text" rank={h.textRank} />
                      <span className="tabular text-ink-3">rrf {(h.rrfScore ?? 0).toFixed(4)}</span>
                    </p>
                  </li>
                ))}
              </ol>
            )}
            {search.data?.embedModel && <p className="mt-3 text-[11px] text-ink-3">Embeddings: {search.data.embedModel}</p>}
          </div>
        </Card>
        <Card title="Documents" bodyClassName="p-2">
          {docs.isLoading ? (
            <LoadingRows rows={4} />
          ) : docs.error ? (
            <ErrorState error={docs.error} />
          ) : (
            <ul>
              {docs.data?.documents?.map((d) => (
                <li key={d.id} className={cx("rounded-md px-2 py-1.5", d.id === focus && "bg-raised ring-1 ring-accent")}>
                  <span className="flex items-center gap-1.5 text-sm text-ink">
                    {d.global && <Globe className="size-3 shrink-0 text-ink-3" aria-label="Ships with Kairos" />}
                    <span className="truncate">{d.title}</span>
                  </span>
                  <span className="text-[11px] text-ink-3">
                    {d.sourceType.replace("_", " ")} · {d.chunks ?? 0} chunks · {ago(d.updatedAt)}
                  </span>
                </li>
              ))}
            </ul>
          )}
        </Card>
      </div>
    </>
  );
}

export default function KnowledgePage() {
  return (
    <Suspense fallback={<LoadingRows rows={4} />}>
      <KnowledgeInner />
    </Suspense>
  );
}
