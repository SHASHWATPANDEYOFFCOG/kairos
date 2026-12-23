// Worker: long-polls every live node, runs handlers with bounded concurrency,
// heartbeats leases every timeout/3, aborts a handler whose lease is lost, and
// reports Complete or Fail with the lease token (architecture §6.4). Same semantics
// as sdk/go/worker.go.
import { ConnectError, Code } from "@connectrpc/connect";
import type { JsonObject, JsonValue } from "@bufbuild/protobuf";
import { hostname } from "node:os";

import { createKairosClient, type KairosClient } from "./client.js";
import type { Task as WireTask } from "./gen/kairos/v1/worker_pb.js";

export interface Task {
  jobId: string;
  kind: string;
  queue: string;
  tenantId: string;
  payload: JsonObject;
  attempt: number;
  idempotencyKey: string;
  traceparent: string;
  leaseToken: bigint;
  timeoutMs: number;
  /** Aborted when the lease is lost or the worker stops: stop work promptly. */
  signal: AbortSignal;
}

export type Handler = (task: Task) => Promise<JsonValue | void> | JsonValue | void;

/** Wrap an error to skip retries: the job goes straight to dead. */
export class PermanentError extends Error {
  constructor(message: string, options?: { cause?: unknown }) {
    super(message, options);
    this.name = "PermanentError";
  }
}

export const isPermanent = (e: unknown): boolean => e instanceof PermanentError;

export interface WorkerOptions {
  url: string; // any node; the rest are discovered with ListNodes
  token: string; // worker-scoped API key (kr_wkr_...)
  queues: string[];
  concurrency?: number; // default 4
  id?: string; // default hostname-pid
  discoverEveryMs?: number; // default 10 000
  drainTimeoutMs?: number; // default 30 000
  log?: (level: "info" | "warn" | "error", msg: string, attrs?: Record<string, unknown>) => void;
}

const SDK_VERSION = "0.1.0";

export class Worker {
  private readonly opt: Required<Omit<WorkerOptions, "log">> & Pick<WorkerOptions, "log">;
  private readonly handlers = new Map<string, Handler>();
  private readonly pollers = new Map<string, AbortController>();
  private readonly inflight = new Set<Promise<void>>();
  private slots: number;
  private slotWaiters: Array<() => void> = [];
  private stopping = new AbortController();

  constructor(opt: WorkerOptions) {
    this.opt = {
      concurrency: 4,
      id: `${hostname()}-${process.pid}`,
      discoverEveryMs: 10_000,
      drainTimeoutMs: 30_000,
      ...opt,
    };
    this.slots = this.opt.concurrency;
  }

  handle(kind: string, h: Handler): this {
    this.handlers.set(kind, h);
    return this;
  }

  /** Runs until stop() or the signal aborts, then drains in-flight handlers. */
  async run(signal?: AbortSignal): Promise<void> {
    signal?.addEventListener("abort", () => this.stop(), { once: true });
    const seed = createKairosClient(this.opt.url, this.opt.token);
    await this.discover(seed);
    const timer = setInterval(() => void this.discover(seed), this.opt.discoverEveryMs);
    await new Promise<void>((resolve) => this.stopping.signal.addEventListener("abort", () => resolve(), { once: true }));
    clearInterval(timer);
    for (const c of this.pollers.values()) c.abort();
    const drained = Promise.allSettled([...this.inflight]);
    await Promise.race([drained, sleep(this.opt.drainTimeoutMs)]);
  }

  stop(): void {
    this.stopping.abort();
  }

  private log(level: "info" | "warn" | "error", msg: string, attrs?: Record<string, unknown>) {
    this.opt.log?.(level, msg, attrs);
  }

  private async discover(seed: KairosClient): Promise<void> {
    let urls = [this.opt.url];
    try {
      const r = await seed.cluster.listNodes({});
      const live = r.nodes.filter((n) => n.live && n.rpcAddress).map((n) => n.rpcAddress);
      if (live.length > 0) urls = live;
    } catch (e) {
      this.log("warn", "node discovery failed; polling the seed URL", { err: String(e) });
    }
    for (const u of urls) {
      if (this.pollers.has(u) || this.stopping.signal.aborted) continue;
      const ctrl = new AbortController();
      this.pollers.set(u, ctrl);
      void this.pollLoop(createKairosClient(u, this.opt.token), ctrl.signal).finally(() => this.pollers.delete(u));
    }
  }

  private async acquire(signal: AbortSignal): Promise<boolean> {
    while (this.slots === 0) {
      if (signal.aborted) return false;
      await new Promise<void>((r) => this.slotWaiters.push(r));
    }
    this.slots--;
    return true;
  }

  private release() {
    this.slots++;
    this.slotWaiters.shift()?.();
  }

  private async pollLoop(c: KairosClient, signal: AbortSignal): Promise<void> {
    let backoff = 100;
    while (!signal.aborted) {
      const free = this.slots;
      if (free === 0) {
        if (!(await this.acquire(signal))) return;
        this.release();
        continue;
      }
      try {
        const stream = c.workers.poll(
          { queues: this.opt.queues, capacity: free, workerId: this.opt.id, sdk: "ts", sdkVersion: SDK_VERSION },
          { signal },
        );
        for await (const msg of stream) {
          if (!msg.task) continue;
          if (!(await this.acquire(signal))) return;
          const p = this.execute(c, msg.task).finally(() => {
            this.release();
            this.inflight.delete(p);
          });
          this.inflight.add(p);
        }
        backoff = 100;
      } catch (e) {
        if (signal.aborted) return;
        // A node that left the cluster stops answering; discovery replaces it.
        if (ConnectError.from(e).code === Code.Unavailable && this.pollers.size > 1) return;
        this.log("warn", "poll failed", { url: c.url, err: String(e) });
        await sleep(backoff);
        backoff = Math.min(backoff * 2, 5_000);
      }
    }
  }

  private async execute(c: KairosClient, w: WireTask): Promise<void> {
    const timeoutMs = (w.timeoutSeconds || 300) * 1000;
    const abort = new AbortController();
    const task: Task = {
      jobId: w.jobId,
      kind: w.kind,
      queue: w.queue,
      tenantId: w.tenantId,
      payload: w.payload ?? {},
      attempt: w.attempt,
      idempotencyKey: w.idempotencyKey,
      traceparent: w.traceparent,
      leaseToken: w.leaseToken,
      timeoutMs,
      signal: abort.signal,
    };
    let lost = false;
    const hb = setInterval(async () => {
      try {
        const r = await c.workers.heartbeat({ workerId: this.opt.id, leases: [{ jobId: task.jobId, leaseToken: task.leaseToken }] });
        if (r.lostJobIds.includes(task.jobId)) {
          lost = true;
          abort.abort(new Error("lease lost"));
        }
      } catch (e) {
        this.log("warn", "heartbeat failed", { jobId: task.jobId, err: String(e) });
      }
    }, Math.max(timeoutMs / 3, 500));

    let result: JsonValue | void = undefined;
    let failure: unknown;
    try {
      const h = this.handlers.get(task.kind);
      if (!h) throw new PermanentError(`no handler registered for kind ${JSON.stringify(task.kind)}`);
      result = await withTimeout(Promise.resolve().then(() => h(task)), timeoutMs, abort);
    } catch (e) {
      failure = e;
    } finally {
      clearInterval(hb);
    }
    if (lost) return; // the job belongs to someone else now; any report would be rejected as stale

    try {
      if (failure === undefined) {
        const obj = result !== null && typeof result === "object" && !Array.isArray(result) ? (result as JsonObject) : result === undefined ? undefined : { value: result };
        await c.workers.complete({ jobId: task.jobId, leaseToken: task.leaseToken, workerId: this.opt.id, result: obj });
      } else {
        const msg = failure instanceof Error ? failure.message : String(failure);
        await c.workers.fail({ jobId: task.jobId, leaseToken: task.leaseToken, workerId: this.opt.id, error: msg.slice(0, 8_000), retryable: !isPermanent(failure) });
      }
    } catch (e) {
      // FailedPrecondition: our lease token is stale; the result was discarded by design.
      this.log("warn", "report failed", { jobId: task.jobId, code: ConnectError.from(e).code, err: String(e) });
    }
  }
}

function withTimeout<T>(p: Promise<T>, ms: number, abort: AbortController): Promise<T> {
  return new Promise<T>((resolve, reject) => {
    const t = setTimeout(() => {
      abort.abort(new Error("handler timed out"));
      reject(new Error(`handler timed out after ${ms} ms`));
    }, ms);
    abort.signal.addEventListener("abort", () => reject(abort.signal.reason), { once: true });
    p.then(resolve, reject).finally(() => clearTimeout(t));
  });
}

const sleep = (ms: number) => new Promise<void>((r) => setTimeout(r, ms));
