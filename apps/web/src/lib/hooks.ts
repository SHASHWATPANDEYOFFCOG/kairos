"use client";

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { useSession } from "./session";

export const LIVE_MS = 2_000;

// useRpc reads one procedure. Live views poll every 2 s; TanStack Query
// pauses polling while the tab is hidden.
export function useRpc<T>(procedure: string, body: object = {}, opts: { live?: boolean; enabled?: boolean } = {}) {
  const { call, status } = useSession();
  return useQuery({
    queryKey: [procedure, body],
    queryFn: () => call<T>(procedure, body),
    refetchInterval: opts.live ? LIVE_MS : false,
    enabled: status === "authenticated" && opts.enabled !== false,
  });
}

// useRpcAction runs a write and refreshes every query whose procedure starts
// with one of the given service prefixes.
export function useRpcAction<B, T = unknown>(procedure: string, invalidate: string[] = []) {
  const { call } = useSession();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: B) => call<T>(procedure, body),
    onSuccess: () =>
      qc.invalidateQueries({
        predicate: (q) => invalidate.some((p) => String(q.queryKey[0]).startsWith(p)),
      }),
  });
}

// useNow is a clock for render-time comparisons (lease expiry and similar),
// ticking every `every` ms so renders stay pure.
export function useNow(every = 1_000): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), every);
    return () => clearInterval(t);
  }, [every]);
  return now;
}
