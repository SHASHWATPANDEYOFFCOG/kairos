"use client";

import { Loader2, MessageSquareText, Recycle, Sparkles, ThumbsDown, ThumbsUp } from "lucide-react";
import Link from "next/link";
import { Button, Card, ErrorState, Skeleton, Tag } from "@/components/ui";
import { ago } from "@/lib/format";
import { useRpc, useRpcAction } from "@/lib/hooks";
import { useSession } from "@/lib/session";
import type { Triage, TriageStatus } from "@/lib/types";
import { RichText } from "./rich-text";

const CONFIDENCE_TONE = { high: "accent", medium: "neutral", low: "warning" } as const;

const STATUS_TEXT: Partial<Record<TriageStatus, string>> = {
  disabled: "AI triage is off for this tenant. An admin can enable it in Settings.",
  unavailable: "This job died before AI triage was enabled, so it has no triage.",
  failed: "Triage could not be produced for this job (the provider was unavailable or the budget ran out).",
};

export function TriagePanel({ jobId }: { jobId: string }) {
  const { can } = useSession();
  const q = useRpc<{ triage?: Triage; status?: TriageStatus }>("kairos.v1.AiService/GetTriage", { jobId }, { live: true });
  const vote = useRpcAction<{ jobId: string; helpful: boolean }>("kairos.v1.AiService/SubmitTriageFeedback", ["kairos.v1.AiService"]);
  const t = q.data?.triage;
  const status = q.data?.status;

  return (
    <Card
      title={
        <span className="inline-flex items-center gap-2">
          <Sparkles className="size-4 text-ai" aria-hidden /> Triage
        </span>
      }
      actions={
        <Link
          href={`/copilot?job=${jobId}`}
          className="inline-flex items-center gap-1 text-xs text-ink-2 hover:text-ink"
        >
          <MessageSquareText className="size-3.5" aria-hidden /> Ask Copilot
        </Link>
      }
    >
      {q.isLoading ? (
        <div className="space-y-2">
          <Skeleton className="h-4 w-3/4" />
          <Skeleton className="h-4 w-1/2" />
        </div>
      ) : q.error ? (
        <ErrorState error={q.error} onRetry={() => q.refetch()} />
      ) : status === "pending" ? (
        <p className="flex items-center gap-2 text-sm text-ink-2">
          <Loader2 className="size-4 animate-spin text-ai" aria-hidden />
          Gathering similar failures, incident notes and runbooks…
        </p>
      ) : !t ? (
        <p className="text-sm text-ink-2">{STATUS_TEXT[status ?? "disabled"] ?? "No triage for this job."}</p>
      ) : (
        <div className="space-y-4">
          <div className="flex flex-wrap items-center gap-2">
            <Tag tone={CONFIDENCE_TONE[t.confidence]}>{t.confidence} confidence</Tag>
            {t.reusedFromJobId && (
              <Link href={`/jobs/${t.reusedFromJobId}`}>
                <Tag>
                  <Recycle className="size-3" aria-hidden /> Reused from an identical failure
                </Tag>
              </Link>
            )}
            <Link href={`/failures/${t.fingerprintId}`} className="text-xs text-accent hover:underline">
              Failure group →
            </Link>
          </div>
          <div>
            <h3 className="mb-1 text-xs font-medium text-ink-3">What happened</h3>
            <RichText text={t.summary} citations={t.citations} />
          </div>
          <div>
            <h3 className="mb-1 text-xs font-medium text-ink-3">Suspected cause</h3>
            <RichText text={t.suspectedCause} citations={t.citations} />
          </div>
          <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line pt-3">
            <p className="text-xs text-ink-3">
              {t.model} · {ago(t.createdAt)}
              {t.removedCitations ? ` · ${t.removedCitations} unverified reference${t.removedCitations > 1 ? "s" : ""} removed` : ""}
            </p>
            {can("developer") && (
              <div className="flex items-center gap-1" role="group" aria-label="Was this triage helpful?">
                <span className="mr-1 text-xs text-ink-3">Helpful?</span>
                <Button
                  size="sm"
                  variant={t.voted && t.myVoteHelpful ? "primary" : "ghost"}
                  aria-pressed={!!(t.voted && t.myVoteHelpful)}
                  busy={vote.isPending && vote.variables?.helpful === true}
                  onClick={() => vote.mutate({ jobId, helpful: true })}
                >
                  <ThumbsUp className="size-3.5" aria-label="Yes" /> {t.helpfulVotes ?? 0}
                </Button>
                <Button
                  size="sm"
                  variant={t.voted && !t.myVoteHelpful ? "secondary" : "ghost"}
                  aria-pressed={!!(t.voted && !t.myVoteHelpful)}
                  busy={vote.isPending && vote.variables?.helpful === false}
                  onClick={() => vote.mutate({ jobId, helpful: false })}
                >
                  <ThumbsDown className="size-3.5" aria-label="No" /> {t.unhelpfulVotes ?? 0}
                </Button>
              </div>
            )}
          </div>
          <p className="text-xs text-ink-3">
            Helpful triages are reused for identical failures in the next 24 hours instead of calling the model again.
          </p>
        </div>
      )}
    </Card>
  );
}
