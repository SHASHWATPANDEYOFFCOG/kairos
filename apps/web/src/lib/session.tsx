"use client";

import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState } from "react";
import { rpc, RpcError } from "./rpc";

export type Role = "viewer" | "developer" | "operator" | "admin";
const rank: Record<Role, number> = { viewer: 1, developer: 2, operator: 3, admin: 4 };

interface Claims {
  sub: string;
  tid: string;
  role: Role;
  exp: number;
}

type Status = "loading" | "anonymous" | "authenticated";

interface SessionValue {
  status: Status;
  claims: Claims | null;
  can: (role: Role) => boolean;
  call: <T>(procedure: string, body?: unknown) => Promise<T>;
  login: (email: string, password: string) => Promise<void>;
  signup: (email: string, password: string, tenantName: string) => Promise<void>;
  logout: () => Promise<void>;
}

const SessionContext = createContext<SessionValue | null>(null);

function decode(token: string): Claims | null {
  try {
    const part = token.split(".")[1].replace(/-/g, "+").replace(/_/g, "/");
    return JSON.parse(atob(part.padEnd(part.length + ((4 - (part.length % 4)) % 4), "=")));
  } catch {
    return null;
  }
}

interface TokenReply {
  accessToken: string;
}

// The access token is kept in memory only. On load and shortly before it
// expires, the HttpOnly refresh cookie is exchanged for a new one.
export function SessionProvider({ children }: { children: React.ReactNode }) {
  const [token, setToken] = useState<string | null>(null);
  const [status, setStatus] = useState<Status>("loading");
  const tokenRef = useRef<string | null>(null);
  const refreshing = useRef<Promise<string | null> | null>(null);

  const accept = useCallback((t: string | null) => {
    tokenRef.current = t;
    setToken(t);
    setStatus(t ? "authenticated" : "anonymous");
  }, []);

  const refresh = useCallback(() => {
    if (!refreshing.current) {
      refreshing.current = rpc<TokenReply>("kairos.v1.AuthService/Refresh", {})
        .then((r) => r.accessToken)
        .catch(() => null)
        .then((t) => {
          accept(t);
          refreshing.current = null;
          return t;
        });
    }
    return refreshing.current;
  }, [accept]);

  useEffect(() => {
    void refresh();
  }, [refresh]);

  const claims = useMemo(() => (token ? decode(token) : null), [token]);

  useEffect(() => {
    if (!claims) return;
    const ms = Math.max(5_000, claims.exp * 1000 - Date.now() - 60_000);
    const id = setTimeout(() => void refresh(), ms);
    return () => clearTimeout(id);
  }, [claims, refresh]);

  const call = useCallback(
    async <T,>(procedure: string, body: unknown = {}): Promise<T> => {
      try {
        return await rpc<T>(procedure, body, tokenRef.current);
      } catch (e) {
        if (e instanceof RpcError && e.code === "unauthenticated") {
          const t = await refresh();
          if (t) return rpc<T>(procedure, body, t);
        }
        throw e;
      }
    },
    [refresh],
  );

  const login = useCallback(
    async (email: string, password: string) => {
      const r = await rpc<TokenReply>("kairos.v1.AuthService/Login", { email, password });
      accept(r.accessToken);
    },
    [accept],
  );

  const signup = useCallback(
    async (email: string, password: string, tenantName: string) => {
      const r = await rpc<TokenReply>("kairos.v1.AuthService/Signup", { email, password, tenantName });
      accept(r.accessToken);
    },
    [accept],
  );

  const logout = useCallback(async () => {
    try {
      await rpc("kairos.v1.AuthService/Logout", {}, tokenRef.current);
    } finally {
      accept(null);
    }
  }, [accept]);

  const can = useCallback((role: Role) => !!claims && rank[claims.role] >= rank[role], [claims]);

  const value = useMemo(
    () => ({ status, claims, can, call, login, signup, logout }),
    [status, claims, can, call, login, signup, logout],
  );
  return <SessionContext.Provider value={value}>{children}</SessionContext.Provider>;
}

export function useSession(): SessionValue {
  const v = useContext(SessionContext);
  if (!v) throw new Error("useSession outside SessionProvider");
  return v;
}
