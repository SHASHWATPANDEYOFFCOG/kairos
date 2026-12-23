"use client";

import { BookOpen, FileText, GitBranch, ListChecks, StickyNote } from "lucide-react";
import Link from "next/link";
import type { Citation } from "@/lib/types";
import { shortId } from "@/lib/format";

// Model output is rendered as plain text (React escapes it) with verified
// [[type:id]] citations turned into chips. Nothing is interpreted as HTML or
// Markdown, so a document that smuggles markup into an answer stays inert.

const REMOVED = "[unverified reference removed]";
const TOKEN = /(\[\[[a-z]+:[^\]]+\]\]|\[unverified reference removed\])/g;

const ICON = { job: ListChecks, run: GitBranch, doc: BookOpen, note: StickyNote } as const;

function href(type: string, id: string): string | null {
  switch (type) {
    case "job":
      return `/jobs/${id}`;
    case "run":
      return `/workflows/runs/${id}`;
    case "doc":
      return `/knowledge?doc=${id}`;
    default:
      return null;
  }
}

export function CitationChip({ type, id, label }: Citation) {
  const Icon = ICON[type as keyof typeof ICON] ?? FileText;
  const text = label ? label : `${type} ${shortId(id)}`;
  const cls =
    "mx-0.5 inline-flex max-w-[16rem] items-center gap-1 rounded border border-[#3d3570] bg-[#1a1730] px-1.5 py-px align-baseline text-[11px] font-medium text-[#c4b9ff] hover:border-ai";
  const to = href(type, id);
  const body = (
    <>
      <Icon className="size-3 shrink-0" aria-hidden />
      <span className="truncate">{text}</span>
    </>
  );
  return to ? (
    <Link href={to} className={cls} title={`${type}:${id}`}>
      {body}
    </Link>
  ) : (
    <span className={cls} title={`${type}:${id}`}>
      {body}
    </span>
  );
}

function Inline({ text, citations }: { text: string; citations?: Citation[] }) {
  const labels = new Map((citations ?? []).map((c) => [`${c.type}:${c.id}`, c.label]));
  return (
    <>
      {text.split(TOKEN).map((part, i) => {
        if (part === REMOVED) {
          return (
            <span key={i} className="mx-0.5 rounded bg-raised px-1 text-[11px] text-ink-3" title="The model cited something it was not shown; the reference was removed.">
              unverified reference removed
            </span>
          );
        }
        const m = /^\[\[([a-z]+):([^\]]+)\]\]$/.exec(part);
        if (m) return <CitationChip key={i} type={m[1]} id={m[2]} label={labels.get(`${m[1]}:${m[2]}`)} />;
        return <span key={i}>{part}</span>;
      })}
    </>
  );
}

export function RichText({ text, citations, className }: { text: string; citations?: Citation[]; className?: string }) {
  const blocks = text.split(/\n{2,}/).filter((b) => b.trim());
  return (
    <div className={className ?? "space-y-2 text-sm leading-relaxed text-ink"}>
      {blocks.map((block, i) => {
        const lines = block.split("\n");
        if (lines.every((l) => /^\s*[-•]\s+/.test(l) || !l.trim())) {
          return (
            <ul key={i} className="list-disc space-y-1 pl-5 marker:text-ink-3">
              {lines.filter((l) => l.trim()).map((l, j) => (
                <li key={j}>
                  <Inline text={l.replace(/^\s*[-•]\s+/, "")} citations={citations} />
                </li>
              ))}
            </ul>
          );
        }
        const [head, ...rest] = lines;
        if (rest.length > 0 && rest.every((l) => /^\s*[-•]\s+/.test(l))) {
          return (
            <div key={i}>
              <p>
                <Inline text={head} citations={citations} />
              </p>
              <ul className="mt-1 list-disc space-y-1 pl-5 marker:text-ink-3">
                {rest.map((l, j) => (
                  <li key={j}>
                    <Inline text={l.replace(/^\s*[-•]\s+/, "")} citations={citations} />
                  </li>
                ))}
              </ul>
            </div>
          );
        }
        return (
          <p key={i} className="whitespace-pre-line">
            <Inline text={block} citations={citations} />
          </p>
        );
      })}
    </div>
  );
}
