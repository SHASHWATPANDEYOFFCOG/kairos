"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { useEffect, useState } from "react";
import { Button, ErrorState, Field, Input } from "@/components/ui";
import { useSession } from "@/lib/session";

export function AuthForm({ mode }: { mode: "login" | "signup" }) {
  const { status, login, signup } = useSession();
  const router = useRouter();
  const [error, setError] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (status === "authenticated") router.replace("/");
  }, [status, router]);

  async function onSubmit(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const f = new FormData(e.currentTarget);
    setBusy(true);
    setError(null);
    try {
      if (mode === "login") await login(String(f.get("email")), String(f.get("password")));
      else await signup(String(f.get("email")), String(f.get("password")), String(f.get("tenant")));
      router.replace("/");
    } catch (err) {
      setError(err);
    } finally {
      setBusy(false);
    }
  }

  return (
    <main className="grid min-h-screen place-items-center px-4 py-12">
      <div className="w-full max-w-sm">
        <div className="mb-8 flex items-center gap-2.5">
          <svg viewBox="0 0 24 24" className="size-7" aria-hidden>
            <circle cx="12" cy="12" r="10" fill="none" stroke="#338ced" strokeWidth="2" />
            <path d="M12 6v6l4 2.5" fill="none" stroke="#e8ebf1" strokeWidth="2" strokeLinecap="round" />
          </svg>
          <span className="text-lg font-semibold tracking-tight">Kairos</span>
        </div>
        <h1 className="text-xl font-semibold tracking-tight">{mode === "login" ? "Sign in" : "Create a tenant"}</h1>
        <p className="mt-1 text-sm text-ink-2">
          {mode === "login"
            ? "Operate queues, jobs, schedules and workflows."
            : "You become the tenant's admin. Invite operators later."}
        </p>
        <form onSubmit={onSubmit} className="mt-6 space-y-4">
          {mode === "signup" && (
            <Field label="Tenant name">
              <Input name="tenant" required maxLength={100} autoComplete="organization" placeholder="Acme Payments" />
            </Field>
          )}
          <Field label="Email">
            <Input name="email" type="email" required autoComplete="email" placeholder="you@company.com" />
          </Field>
          <Field label="Password" hint={mode === "signup" ? "At least 12 characters." : undefined}>
            <Input
              name="password"
              type="password"
              required
              minLength={mode === "signup" ? 12 : undefined}
              autoComplete={mode === "login" ? "current-password" : "new-password"}
            />
          </Field>
          {error ? <ErrorState error={error} /> : null}
          <Button type="submit" variant="primary" busy={busy} className="w-full">
            {mode === "login" ? "Sign in" : "Create tenant"}
          </Button>
        </form>
        <p className="mt-6 text-sm text-ink-2">
          {mode === "login" ? (
            <>
              New to Kairos?{" "}
              <Link href="/signup" className="text-accent hover:underline">
                Create a tenant
              </Link>
            </>
          ) : (
            <>
              Already have an account?{" "}
              <Link href="/login" className="text-accent hover:underline">
                Sign in
              </Link>
            </>
          )}
        </p>
      </div>
    </main>
  );
}
