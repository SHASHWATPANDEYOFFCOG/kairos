"use client";

import { Check, ChevronRight, Loader2, MessageSquarePlus, Play, Send, ShieldCheck, Sparkles, Wrench } from "lucide-react";
import { useRouter, useSearchParams } from "next/navigation";
import { Suspense, useEffect, useRef, useState } from "react";
import { RichText } from "@/components/rich-text";
import { Button, Card, cx, EmptyState, ErrorState, LoadingRows, PageHeader, Tag, Textarea } from "@/components/ui";
import { ago } from "@/lib/format";
import { useRpc } from "@/lib/hooks";
import { useSession } from "@/lib/session";
import type { ActionCard, CopilotMessage, CopilotSession } from "@/lib/types";
import { useQueryClient } from "@tanstack/react-query";

const SUGGESTIONS = [
  "What's failing right now?",
  "Which queues have a backlog?",
  "Are all partitions owned?",
  "How should I handle a poison job?",
];

function ActionCardView({ a }: { a: ActionCard }) {
  const { can, call } = useSession();
  const qc = useQueryClient();
  const [state, setState] = useState<"idle" | "confirm" | "running" | "done">("idle");
  const [error, setError] = useState<unknown>(null);
  const allowed = can(a.requiredRole);
  return (
    <div className="mt-3 rounded-md border border-line-strong bg-sunken p-3">
      <div className="flex flex-wrap items-center gap-2">
        <ShieldCheck className="size-4 text-accent" aria-hidden />
        <span className="text-sm font-medium text-ink">{a.action.replaceAll("_", " ")}</span>
        <code className="truncate font-mono text-xs text-ink-2">{a.target}</code>
        <Tag>needs {a.requiredRole}</Tag>
      </div>
      <div className="mt-2">
        <RichText text={a.reason} className="text-sm text-ink-2" />
      </div>
      <p className="mt-2 font-mono text-[11px] text-ink-3">
        {a.procedure} {a.requestJson}
      </p>
      <div className="mt-3 flex items-center gap-2">
        {state === "done" ? (
          <span className="inline-flex items-center gap-1 text-xs text-good">
            <Check className="size-3.5" aria-hidden /> Done
          </span>
        ) : state === "confirm" ? (
          <>
            <Button
              size="sm"
              variant="primary"
              onClick={async () => {
                setState("running");
                setError(null);
                try {
                  await call(a.procedure.replace(/^\//, ""), JSON.parse(a.requestJson));
                  await qc.invalidateQueries();
                  setState("done");
                } catch (e) {
                  setError(e);
                  setState("idle");
                }
              }}
            >
              Confirm
            </Button>
            <Button size="sm" variant="ghost" onClick={() => setState("idle")}>
              Cancel
            </Button>
          </>
        ) : (
          <Button size="sm" disabled={!allowed} busy={state === "running"} onClick={() => setState("confirm")} title={allowed ? undefined : `Requires the ${a.requiredRole} role`}>
            <Play className="size-3.5" aria-hidden /> Run as me
          </Button>
        )}
        {!allowed && <span className="text-xs text-ink-3">Your role can&apos;t run this.</span>}
      </div>
      {error ? (
        <div className="mt-2">
          <ErrorState error={error} />
        </div>
      ) : null}
    </div>
  );
}

function Message({ m }: { m: CopilotMessage }) {
  const [open, setOpen] = useState(false);
  if (m.role === "user") {
    return (
      <div className="flex justify-end">
        <p className="max-w-[80%] whitespace-pre-line rounded-lg bg-accent-soft px-3 py-2 text-sm text-ink">{m.content}</p>
      </div>
    );
  }
  return (
    <div className="flex gap-3">
      <span className="mt-0.5 flex size-6 shrink-0 items-center justify-center rounded-full bg-[#1a1730]">
        <Sparkles className="size-3.5 text-ai" aria-hidden />
      </span>
      <div className="min-w-0 flex-1">
        {m.toolCalls && m.toolCalls.length > 0 && (
          <button type="button" onClick={() => setOpen((o) => !o)} className="mb-2 inline-flex items-center gap-1 text-xs text-ink-3 hover:text-ink-2" aria-expanded={open}>
            <ChevronRight className={cx("size-3.5 transition-transform", open && "rotate-90")} aria-hidden />
            <Wrench className="size-3" aria-hidden /> {m.toolCalls.length} lookup{m.toolCalls.length > 1 ? "s" : ""}
          </button>
        )}
        {open && (
          <ul className="mb-2 space-y-1 border-l border-line pl-3">
            {m.toolCalls?.map((t, i) => (
              <li key={i} className={cx("text-xs", t.error ? "text-critical-ink" : "text-ink-2")}>
                {t.summary} <span className="tabular text-ink-3">· {t.durationMs ?? 0} ms</span>
              </li>
            ))}
          </ul>
        )}
        <RichText text={m.content} citations={m.citations} />
        {m.actions?.map((a, i) => <ActionCardView key={i} a={a} />)}
      </div>
    </div>
  );
}

function CopilotInner() {
  const router = useRouter();
  const params = useSearchParams();
  const { call } = useSession();
  const qc = useQueryClient();
  const sessionId = params.get("s") ?? "";
  const contextJob = params.get("job") ?? "";
  const sessions = useRpc<{ sessions?: CopilotSession[] }>("kairos.v1.AiService/ListCopilotSessions");
  const history = useRpc<{ messages?: CopilotMessage[] }>("kairos.v1.AiService/GetCopilotSession", { id: sessionId }, { enabled: !!sessionId });
  const [pending, setPending] = useState<string | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [draft, setDraft] = useState(contextJob ? "Why did this job fail, and what should I do?" : "");
  const end = useRef<HTMLDivElement>(null);
  const messages = sessionId ? (history.data?.messages ?? []) : [];

  useEffect(() => {
    end.current?.scrollIntoView({ behavior: "smooth", block: "end" });
  }, [messages.length, pending]);

  async function ask(question: string) {
    if (!question.trim() || pending) return;
    setPending(question);
    setError(null);
    setDraft("");
    try {
      const r = await call<{ sessionId: string }>("kairos.v1.AiService/AskCopilot", {
        sessionId,
        question,
        contextJobId: sessionId ? "" : contextJob,
      });
      await qc.invalidateQueries({ predicate: (q) => String(q.queryKey[0]).startsWith("kairos.v1.AiService/") });
      if (r.sessionId !== sessionId) router.replace(`/copilot?s=${r.sessionId}`);
    } catch (e) {
      setError(e);
      setDraft(question);
    } finally {
      setPending(null);
    }
  }

  return (
    <>
      <PageHeader
        title="Copilot"
        description="Ask about jobs, queues, failures and the cluster. It looks things up with your permissions, cites what it found, and never changes anything itself."
        actions={
          <Button onClick={() => router.push("/copilot")}>
            <MessageSquarePlus className="size-4" aria-hidden /> New conversation
          </Button>
        }
      />
      <div className="grid gap-6 lg:grid-cols-[16rem_1fr]">
        <Card title="History" bodyClassName="p-2" className="hidden lg:block">
          {sessions.isLoading ? (
            <LoadingRows rows={3} />
          ) : (sessions.data?.sessions ?? []).length === 0 ? (
            <p className="p-2 text-xs text-ink-3">No conversations yet.</p>
          ) : (
            <ul>
              {sessions.data?.sessions?.map((s) => (
                <li key={s.id}>
                  <button
                    type="button"
                    onClick={() => router.push(`/copilot?s=${s.id}`)}
                    className={cx(
                      "w-full rounded-md px-2 py-1.5 text-left hover:bg-raised",
                      s.id === sessionId && "bg-raised",
                    )}
                  >
                    <span className="block truncate text-sm text-ink">{s.title || "Untitled"}</span>
                    <span className="text-[11px] text-ink-3">{ago(s.createdAt)}</span>
                  </button>
                </li>
              ))}
            </ul>
          )}
        </Card>
        <Card bodyClassName="flex min-h-[60vh] flex-col p-0">
          <div className="flex-1 space-y-6 overflow-y-auto p-4" aria-live="polite">
            {sessionId && history.isLoading ? (
              <LoadingRows rows={3} />
            ) : messages.length === 0 && !pending ? (
              <EmptyState title="Ask anything about your Kairos tenant" icon={Sparkles}>
                {contextJob && <p className="mb-2">Asking about job <code className="font-mono text-xs">{contextJob.slice(-12)}</code>.</p>}
                <div className="mt-3 flex flex-wrap justify-center gap-2">
                  {SUGGESTIONS.map((s) => (
                    <button key={s} type="button" onClick={() => void ask(s)} className="rounded-full border border-line px-3 py-1 text-xs text-ink-2 hover:border-line-strong hover:text-ink">
                      {s}
                    </button>
                  ))}
                </div>
              </EmptyState>
            ) : (
              messages.map((m) => <Message key={m.id} m={m} />)
            )}
            {pending && (
              <>
                <Message m={{ id: "pending", role: "user", content: pending }} />
                <p className="flex items-center gap-2 pl-9 text-sm text-ink-3">
                  <Loader2 className="size-4 animate-spin text-ai" aria-hidden /> Looking things up…
                </p>
              </>
            )}
            {error ? <ErrorState error={error} /> : null}
            <div ref={end} />
          </div>
          <form
            className="flex items-end gap-2 border-t border-line p-3"
            onSubmit={(e) => {
              e.preventDefault();
              void ask(draft);
            }}
          >
            <Textarea
              value={draft}
              onChange={(e) => setDraft(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter" && !e.shiftKey) {
                  e.preventDefault();
                  void ask(draft);
                }
              }}
              rows={2}
              maxLength={4000}
              placeholder="Why are jobs in the payments queue dying?"
              aria-label="Your question"
              className="resize-none font-sans text-sm"
            />
            <Button type="submit" variant="primary" busy={!!pending} disabled={!draft.trim()} aria-label="Send">
              <Send className="size-4" aria-hidden />
            </Button>
          </form>
        </Card>
      </div>
    </>
  );
}

export default function CopilotPage() {
  return (
    <Suspense fallback={<LoadingRows rows={4} />}>
      <CopilotInner />
    </Suspense>
  );
}
