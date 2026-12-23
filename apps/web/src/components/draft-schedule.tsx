"use client";

import { AlertTriangle, Sparkles, Wand2 } from "lucide-react";
import { useState } from "react";
import { Button, ErrorState, Input, Tag } from "@/components/ui";
import { useSession } from "@/lib/session";
import type { ScheduleDraft } from "@/lib/types";

const EXAMPLES = ["every weekday at 9am IST", "every 15 minutes during business hours", "on the 1st of every month at 6am"];

export function DraftSchedule({
  zone,
  onApply,
}: {
  zone: string;
  onApply: (d: { cronExpr: string; timezone?: string; misfirePolicy?: string }) => void;
}) {
  const { call } = useSession();
  const [text, setText] = useState("");
  const [draft, setDraft] = useState<ScheduleDraft | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);

  async function run(description: string) {
    if (!description.trim()) return;
    setBusy(true);
    setError(null);
    try {
      setDraft(await call<ScheduleDraft>("kairos.v1.AiService/DraftSchedule", { description, defaultTimezone: zone }));
    } catch (e) {
      setDraft(null);
      setError(e);
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="rounded-md border border-[#3d3570] bg-[#14122a] p-4">
      <p className="mb-2 flex items-center gap-1.5 text-xs font-medium text-[#c4b9ff]">
        <Sparkles className="size-3.5" aria-hidden /> Describe it in plain English
      </p>
      <form
        className="flex gap-2"
        onSubmit={(e) => {
          e.preventDefault();
          void run(text);
        }}
      >
        <Input
          value={text}
          onChange={(e) => setText(e.target.value)}
          placeholder="every weekday at 9am IST"
          aria-label="Schedule description"
          maxLength={500}
        />
        <Button type="submit" busy={busy} disabled={!text.trim()}>
          <Wand2 className="size-3.5" aria-hidden /> Draft
        </Button>
      </form>
      {!draft && !error && (
        <div className="mt-2 flex flex-wrap gap-1.5">
          {EXAMPLES.map((ex) => (
            <button
              key={ex}
              type="button"
              onClick={() => {
                setText(ex);
                void run(ex);
              }}
              className="rounded border border-line px-1.5 py-0.5 text-[11px] text-ink-2 hover:border-line-strong hover:text-ink"
            >
              {ex}
            </button>
          ))}
        </div>
      )}
      {error ? (
        <div className="mt-3">
          <ErrorState error={error} />
        </div>
      ) : null}
      {draft && (
        <div className="mt-3 space-y-3">
          <div className="flex flex-wrap items-center gap-2">
            <code className="rounded bg-sunken px-2 py-1 font-mono text-sm text-ink">{draft.cronExpr}</code>
            <Tag>{draft.timezone}</Tag>
            <Tag>misfire: {draft.misfirePolicy.replace("_", " ")}</Tag>
            {draft.repaired && <Tag tone="warning">repaired once</Tag>}
          </div>
          <p className="text-sm text-ink">{draft.explanation}</p>
          {draft.assumptions && draft.assumptions.length > 0 && (
            <ul className="list-disc space-y-0.5 pl-5 text-xs text-ink-2 marker:text-ink-3">
              {draft.assumptions.map((a) => (
                <li key={a}>{a}</li>
              ))}
            </ul>
          )}
          {draft.dstWarnings?.map((w) => (
            <p key={w} className="flex items-start gap-1.5 text-xs text-warning">
              <AlertTriangle className="mt-0.5 size-3.5 shrink-0" aria-hidden /> {w}
            </p>
          ))}
          {draft.wallTimes && draft.wallTimes.length > 0 && (
            <p className="font-mono text-xs text-ink-3">Next: {draft.wallTimes.slice(0, 3).join(" · ")}</p>
          )}
          <Button
            size="sm"
            variant="primary"
            onClick={() => onApply({ cronExpr: draft.cronExpr, timezone: draft.timezone, misfirePolicy: draft.misfirePolicy })}
          >
            Use this schedule
          </Button>
          <p className="text-[11px] text-ink-3">Fire times are computed by Kairos&apos;s own cron parser, not the model.</p>
        </div>
      )}
    </div>
  );
}
