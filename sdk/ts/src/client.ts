// Typed Connect clients for every Kairos service, sharing one transport that
// adds the bearer token (a JWT or an API key) to every call.
import { createClient, type Client, type Interceptor, type Transport } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-node";
import { create, type JsonObject } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";

import { AuthService } from "./gen/kairos/v1/auth_pb.js";
import { ClusterService } from "./gen/kairos/v1/cluster_pb.js";
import { CronService } from "./gen/kairos/v1/cron_pb.js";
import { EnqueueRequestSchema, JobService, type EnqueueResponse } from "./gen/kairos/v1/job_pb.js";
import { QueueService } from "./gen/kairos/v1/queue_pb.js";
import { WorkerService } from "./gen/kairos/v1/worker_pb.js";
import { WorkflowService } from "./gen/kairos/v1/workflow_pb.js";

export interface KairosClient {
  readonly url: string;
  auth: Client<typeof AuthService>;
  jobs: Client<typeof JobService>;
  queues: Client<typeof QueueService>;
  workers: Client<typeof WorkerService>;
  cluster: Client<typeof ClusterService>;
  cron: Client<typeof CronService>;
  workflows: Client<typeof WorkflowService>;
  /** Enqueue one job. Options mirror EnqueueRequest. */
  enqueue(opts: EnqueueOptions): Promise<EnqueueResponse>;
}

export interface EnqueueOptions {
  queue: string;
  kind: string;
  payload?: JsonObject;
  idempotencyKey?: string;
  concurrencyKey?: string;
  priority?: number;
  maxAttempts?: number;
  timeoutSeconds?: number;
  runAt?: Date;
}

/** Bearer-token interceptor; an empty token sends no header (for Signup/Login). */
export function authInterceptor(token: string): Interceptor {
  return (next) => async (req) => {
    if (token) req.header.set("Authorization", `Bearer ${token}`);
    return next(req);
  };
}

export function createTransport(baseUrl: string, token: string): Transport {
  return createConnectTransport({
    baseUrl,
    httpVersion: "1.1", // Connect server streaming works over HTTP/1.1, so no TLS is needed locally
    interceptors: [authInterceptor(token)],
  });
}

export function createKairosClient(baseUrl: string, token: string, transport?: Transport): KairosClient {
  const t = transport ?? createTransport(baseUrl, token);
  const jobs = createClient(JobService, t);
  return {
    url: baseUrl,
    auth: createClient(AuthService, t),
    jobs,
    queues: createClient(QueueService, t),
    workers: createClient(WorkerService, t),
    cluster: createClient(ClusterService, t),
    cron: createClient(CronService, t),
    workflows: createClient(WorkflowService, t),
    enqueue: (o) =>
      jobs.enqueue(
        create(EnqueueRequestSchema, {
          queue: o.queue,
          kind: o.kind,
          payload: o.payload,
          idempotencyKey: o.idempotencyKey ?? "",
          concurrencyKey: o.concurrencyKey ?? "",
          priority: o.priority ?? 0,
          maxAttempts: o.maxAttempts ?? 0,
          timeoutSeconds: o.timeoutSeconds ?? 0,
          runAt: o.runAt ? timestampFromDate(o.runAt) : undefined,
        }),
      ),
  };
}
