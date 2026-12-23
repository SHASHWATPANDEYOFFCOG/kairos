// Minimal Connect-protocol client: POST /<service>/<method> with a JSON body.
// The same calls work from curl, which keeps the dashboard honest about the API.

export class RpcError extends Error {
  readonly code: string;
  readonly status: number;
  readonly requestId?: string;

  constructor(code: string, message: string, status: number) {
    const m = /\s*\(request_id=([0-9a-f]+)\)\s*$/.exec(message);
    super(m ? message.slice(0, m.index) : message);
    this.code = code;
    this.status = status;
    this.requestId = m?.[1];
  }
}

export async function rpc<Res>(procedure: string, body: unknown, token?: string | null): Promise<Res> {
  const headers: Record<string, string> = { "Content-Type": "application/json" };
  if (token) headers.Authorization = `Bearer ${token}`;
  let res: Response;
  try {
    res = await fetch(`/${procedure}`, {
      method: "POST",
      headers,
      body: JSON.stringify(body ?? {}),
      credentials: "same-origin",
      cache: "no-store",
    });
  } catch {
    throw new RpcError("unavailable", "Kairos API is unreachable", 0);
  }
  const text = await res.text();
  let data: Record<string, unknown> = {};
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      throw new RpcError("unavailable", `Kairos API returned HTTP ${res.status}`, res.status);
    }
  }
  if (!res.ok) {
    throw new RpcError(String(data.code ?? "unknown"), String(data.message ?? res.statusText), res.status);
  }
  return data as Res;
}
