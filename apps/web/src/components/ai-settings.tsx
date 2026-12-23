"use client";

import { Sparkles } from "lucide-react";
import { useState } from "react";
import {
  Button,
  Card,
  ErrorState,
  Field,
  Input,
  LoadingRows,
  Tag,
} from "@/components/ui";
import { fmtInt, fmtTime, num } from "@/lib/format";
import { useRpc, useRpcAction } from "@/lib/hooks";
import type { AiSettingsT, FeatureUsage } from "@/lib/types";

interface Usage {
  tokensUsed?: string;
  monthlyTokenBudget?: string;
  resetsAt?: string;
  features?: FeatureUsage[];
}

function Toggle({
  checked,
  onChange,
  label,
  hint,
}: {
  checked: boolean;
  onChange: (v: boolean) => void;
  label: string;
  hint: string;
}) {
  return (
    <label className="flex cursor-pointer items-start gap-3">
      <input
        type="checkbox"
        checked={checked}
        onChange={(e) => onChange(e.target.checked)}
        className="mt-0.5 size-4 accent-[var(--color-accent)]"
      />
      <span>
        <span className="block text-sm text-ink">{label}</span>
        <span className="block text-xs text-ink-3">{hint}</span>
      </span>
    </label>
  );
}

export function AiSettings() {
  const settings = useRpc<{ settings?: AiSettingsT }>(
    "kairos.v1.AiService/GetAiSettings",
  );
  const usage = useRpc<Usage>("kairos.v1.AiService/GetAiUsage");
  const s = settings.data?.settings;
  return (
    <Card
      title={
        <span className="inline-flex items-center gap-2">
          <Sparkles className="size-4 text-ai" aria-hidden /> AI features
        </span>
      }
      actions={
        s && (
          <Tag tone="ai">
            {s.provider === "local" ? "Local provider" : s.provider}
          </Tag>
        )
      }
    >
      {settings.isLoading ? (
        <LoadingRows rows={3} />
      ) : settings.error ? (
        <ErrorState error={settings.error} onRetry={() => settings.refetch()} />
      ) : s ? (
        <SettingsForm key={JSON.stringify(s)} s={s} usage={usage.data} />
      ) : null}
    </Card>
  );
}

function SettingsForm({ s, usage }: { s: AiSettingsT; usage?: Usage }) {
  const save = useRpcAction<Record<string, unknown>>(
    "kairos.v1.AiService/UpdateAiSettings",
    ["kairos.v1.AiService"],
  );
  const [enabled, setEnabled] = useState(!!s.enabled);
  const [external, setExternal] = useState(!!s.externalProviderAllowed);
  const [budget, setBudget] = useState(s.monthlyTokenBudget ?? "2000000");
  const [fields, setFields] = useState((s.sendPayloadFields ?? []).join(", "));
  const used = num(usage?.tokensUsed);
  const cap = num(usage?.monthlyTokenBudget);
  const pct = cap > 0 ? Math.min(100, (used / cap) * 100) : 0;
  return (
    <form
      className="space-y-4"
      onSubmit={(e) => {
        e.preventDefault();
        save.mutate({
          enabled,
          externalProviderAllowed: external,
          monthlyTokenBudget: budget,
          sendPayloadFields: fields
            .split(",")
            .map((f) => f.trim())
            .filter(Boolean),
        });
      }}
    >
      <Toggle
        checked={enabled}
        onChange={setEnabled}
        label="Enable AI triage and Copilot"
        hint="Dead jobs get an explanation grounded in similar failures, incident notes and runbooks."
      />
      <Toggle
        checked={external}
        onChange={setExternal}
        label="Allow an external model provider"
        hint="Off: everything runs on the in-process local provider and nothing leaves this deployment. Secrets and personal data are redacted either way."
      />
      <div className="grid gap-4 sm:grid-cols-2">
        <Field label="Monthly token budget">
          <Input
            inputMode="numeric"
            value={budget}
            onChange={(e) => setBudget(e.target.value.replace(/\D/g, ""))}
          />
        </Field>
        <Field
          label="Payload fields the model may see"
          hint="Comma-separated allow-list. Empty sends no payload."
        >
          <Input
            value={fields}
            onChange={(e) => setFields(e.target.value)}
            placeholder="invoice_id, region"
          />
        </Field>
      </div>
      <div className="flex items-center gap-3">
        <Button type="submit" variant="primary" busy={save.isPending}>
          Save
        </Button>
        {save.isSuccess && !save.isPending && (
          <span className="text-xs text-good">Saved</span>
        )}
        {s?.model && (
          <span className="text-xs text-ink-3">Model: {s.model}</span>
        )}
      </div>
      {save.error ? <ErrorState error={save.error} /> : null}

      <div className="border-t border-line pt-4">
        <div className="mb-1.5 flex items-baseline justify-between text-xs">
          <span className="text-ink-2">Tokens this month</span>
          <span className="tabular text-ink">
            {fmtInt(used)} / {fmtInt(cap)}
          </span>
        </div>
        <div
          className="h-2 overflow-hidden rounded-full bg-sunken"
          role="meter"
          aria-valuemin={0}
          aria-valuemax={cap}
          aria-valuenow={used}
          aria-label="Monthly token budget used"
        >
          <div
            className="h-full rounded-full"
            style={{
              width: `${pct}%`,
              background:
                pct >= 90 ? "var(--color-critical)" : "var(--color-ai)",
            }}
          />
        </div>
        {usage?.resetsAt && (
          <p className="mt-1 text-xs text-ink-3">
            Resets {fmtTime(usage.resetsAt)}
          </p>
        )}
        {usage?.features && usage.features.length > 0 && (
          <table className="mt-3 w-full text-left text-xs">
            <thead>
              <tr className="text-ink-3">
                <th className="pb-1 font-medium">Feature</th>
                <th className="pb-1 text-right font-medium">Calls</th>
                <th className="pb-1 text-right font-medium">Tokens</th>
                <th className="pb-1 text-right font-medium">Cache hits</th>
                <th className="pb-1 text-right font-medium">Cost</th>
              </tr>
            </thead>
            <tbody className="tabular text-ink-2">
              {usage.features.map((f) => (
                <tr key={f.feature} className="border-t border-line/60">
                  <td className="py-1 text-ink">
                    {f.feature.replace("_", " ")}
                  </td>
                  <td className="py-1 text-right">{fmtInt(f.requests)}</td>
                  <td className="py-1 text-right">
                    {fmtInt(num(f.tokensIn) + num(f.tokensOut))}
                  </td>
                  <td className="py-1 text-right">{fmtInt(f.cacheHits)}</td>
                  <td className="py-1 text-right">
                    ${(num(f.costMicros) / 1e6).toFixed(4)}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>
    </form>
  );
}
