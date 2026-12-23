"use client";

import { KeyRound, Plus, RefreshCw, ShieldAlert } from "lucide-react";
import { useState } from "react";
import { AiSettings } from "@/components/ai-settings";
import { Button, Card, CopyId, EmptyState, ErrorState, Field, Input, LoadingRows, PageHeader, Select, Table, Tag, Td, Th } from "@/components/ui";
import { ago, fmtTime } from "@/lib/format";
import { useRpc, useRpcAction } from "@/lib/hooks";
import { useSession } from "@/lib/session";
import type { ApiKey } from "@/lib/types";

const SCOPES: Record<string, string> = {
  API_KEY_SCOPE_FULL: "full",
  API_KEY_SCOPE_WORKER: "worker",
  API_KEY_SCOPE_INGEST: "ingest",
};

function SecretOnce({ label, secret, onDismiss }: { label: string; secret: string; onDismiss: () => void }) {
  return (
    <div className="mb-4 rounded-md border border-[#6b5313] bg-[#261f0c] p-4">
      <p className="flex items-center gap-2 text-sm font-medium text-warning">
        <ShieldAlert className="size-4" /> {label}: copy it now. It is shown only once.
      </p>
      <div className="mt-2 flex flex-wrap items-center justify-between gap-2 rounded bg-sunken px-3 py-2">
        <CopyId value={secret} />
        <Button size="sm" variant="ghost" onClick={onDismiss}>
          Done
        </Button>
      </div>
    </div>
  );
}

function ApiKeys() {
  const keys = useRpc<{ keys?: ApiKey[] }>("kairos.v1.AuthService/ListApiKeys");
  const create = useRpcAction<{ name: string; scope: string }, { secret?: string }>("kairos.v1.AuthService/CreateApiKey", [
    "kairos.v1.AuthService/ListApiKeys",
  ]);
  const revoke = useRpcAction<{ id: string }>("kairos.v1.AuthService/RevokeApiKey", ["kairos.v1.AuthService/ListApiKeys"]);
  const [secret, setSecret] = useState<string | null>(null);
  const [adding, setAdding] = useState(false);
  const list = keys.data?.keys ?? [];

  return (
    <Card
      title="API keys"
      actions={
        !adding ? (
          <Button size="sm" onClick={() => setAdding(true)}>
            <Plus className="size-3.5" /> New key
          </Button>
        ) : null
      }
      bodyClassName="pb-1"
    >
      {secret && <SecretOnce label="New API key" secret={secret} onDismiss={() => setSecret(null)} />}
      {adding && (
        <form
          className="mb-4 grid gap-3 rounded-md border border-line bg-sunken p-3 sm:grid-cols-[1fr_180px_auto]"
          onSubmit={(e) => {
            e.preventDefault();
            const f = new FormData(e.currentTarget);
            create.mutate(
              { name: String(f.get("name")), scope: String(f.get("scope")) },
              {
                onSuccess: (r) => {
                  setSecret(r.secret ?? null);
                  setAdding(false);
                },
              },
            );
          }}
        >
          <Field label="Name">
            <Input name="name" required maxLength={100} placeholder="billing-workers" />
          </Field>
          <Field label="Scope">
            <Select name="scope" defaultValue="API_KEY_SCOPE_WORKER">
              <option value="API_KEY_SCOPE_WORKER">worker: poll and complete jobs</option>
              <option value="API_KEY_SCOPE_INGEST">ingest: enqueue only</option>
              <option value="API_KEY_SCOPE_FULL">full: every API</option>
            </Select>
          </Field>
          <div className="flex items-end gap-2">
            <Button type="submit" variant="primary" busy={create.isPending}>
              Create
            </Button>
            <Button type="button" variant="ghost" onClick={() => setAdding(false)}>
              Cancel
            </Button>
          </div>
          {create.error ? (
            <div className="sm:col-span-3">
              <ErrorState error={create.error} />
            </div>
          ) : null}
        </form>
      )}
      {keys.isLoading ? (
        <LoadingRows rows={3} />
      ) : keys.error ? (
        <ErrorState error={keys.error} />
      ) : list.length === 0 ? (
        <EmptyState title="No API keys" icon={KeyRound}>
          Workers and services authenticate with scoped API keys. Keys are stored as argon2id hashes.
        </EmptyState>
      ) : (
        <Table>
          <thead>
            <tr>
              <Th>Name</Th>
              <Th>Prefix</Th>
              <Th>Scope</Th>
              <Th>Created</Th>
              <Th>Last used</Th>
              <Th>
                <span className="sr-only">Actions</span>
              </Th>
            </tr>
          </thead>
          <tbody>
            {list.map((k) => (
              <tr key={k.id} className={k.revokedAt ? "opacity-60" : undefined}>
                <Td className="text-sm text-ink">{k.name}</Td>
                <Td className="font-mono text-xs text-ink-2">{k.prefix}</Td>
                <Td>
                  <Tag>{SCOPES[k.scope ?? ""] ?? k.scope}</Tag>
                </Td>
                <Td className="text-xs text-ink-2">{fmtTime(k.createdAt)}</Td>
                <Td className="text-xs text-ink-2">{k.lastUsedAt ? ago(k.lastUsedAt) : "never"}</Td>
                <Td className="text-right">
                  {k.revokedAt ? (
                    <span className="text-xs text-ink-3">revoked {ago(k.revokedAt)}</span>
                  ) : (
                    <Button size="sm" variant="danger" busy={revoke.isPending && revoke.variables?.id === k.id} onClick={() => revoke.mutate({ id: k.id })}>
                      Revoke
                    </Button>
                  )}
                </Td>
              </tr>
            ))}
          </tbody>
        </Table>
      )}
    </Card>
  );
}

function SigningSecret() {
  const rotate = useRpcAction<Record<string, never>, { secret?: string; previousExpiresAt?: string }>(
    "kairos.v1.AuthService/RotateSigningSecret",
  );
  const [result, setResult] = useState<{ secret?: string; previousExpiresAt?: string } | null>(null);
  return (
    <Card title="Callback signing secret">
      {result?.secret && <SecretOnce label="New signing secret" secret={result.secret} onDismiss={() => setResult(null)} />}
      <p className="text-sm text-ink-2">
        HTTP callbacks are signed with HMAC-SHA256 over the timestamp and body. Rotating keeps the previous secret valid for 24 hours so
        receivers can accept both while they switch.
      </p>
      {result?.previousExpiresAt && (
        <p className="mt-2 text-xs text-ink-3">Previous secret expires {fmtTime(result.previousExpiresAt)}.</p>
      )}
      <Button className="mt-4" busy={rotate.isPending} onClick={() => rotate.mutate({}, { onSuccess: setResult })}>
        <RefreshCw className="size-4" /> Rotate secret
      </Button>
      {rotate.error ? (
        <div className="mt-3">
          <ErrorState error={rotate.error} />
        </div>
      ) : null}
    </Card>
  );
}

export default function SettingsPage() {
  const { can, claims } = useSession();
  return (
    <>
      <PageHeader title="Settings" description="API keys, callback signing and AI features for this tenant." />
      {!can("admin") ? (
        <Card>
          <EmptyState title="Admins only" icon={ShieldAlert}>
            Your role is <span className="capitalize">{claims?.role}</span>. Ask a tenant admin to change settings.
          </EmptyState>
        </Card>
      ) : (
        <div className="space-y-6">
          <ApiKeys />
          <div className="grid gap-6 lg:grid-cols-2">
            <SigningSecret />
            <AiSettings />
          </div>
        </div>
      )}
    </>
  );
}
