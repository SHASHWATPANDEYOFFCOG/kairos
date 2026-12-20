// Unit tests always run. The end-to-end test runs against a live kairos-server
// when KAIROS_TEST_URL is set (see sdk/ts/README.md).
import { test } from "node:test";
import assert from "node:assert/strict";
import { randomUUID } from "node:crypto";

import { createKairosClient, Worker, PermanentError, isPermanent, ApiKeyScope, JobState } from "../src/index.js";

test("PermanentError is recognised and keeps its cause", () => {
  const cause = new Error("403 from upstream");
  const e = new PermanentError("card declined", { cause });
  assert.ok(isPermanent(e));
  assert.equal(e.cause, cause);
  assert.ok(!isPermanent(new Error("transient")));
});

test("client sends the bearer token", async () => {
  let seen = "";
  const { createRouterTransport } = await import("@connectrpc/connect");
  const { QueueService } = await import("../src/gen/kairos/v1/queue_pb.js");
  const transport = createRouterTransport(({ service }) => {
    service(QueueService, {
      listQueues: (_req, ctx) => {
        seen = ctx.requestHeader.get("Authorization") ?? "";
        return { queues: [], nextPageToken: "" };
      },
    });
  }, { transport: { interceptors: [(next) => (req) => { req.header.set("Authorization", "Bearer kr_wkr_test"); return next(req); }] } });
  const c = createKairosClient("http://unused", "kr_wkr_test", transport);
  await c.queues.listQueues({});
  assert.equal(seen, "Bearer kr_wkr_test");
});

const url = process.env.KAIROS_TEST_URL;

test("worker processes jobs end to end against a live server", { skip: !url && "KAIROS_TEST_URL not set", timeout: 60_000 }, async () => {
  const anon = createKairosClient(url!, "");
  const su = await anon.auth.signup({ email: `ts-${randomUUID()}@example.com`, password: "correct horse battery", tenantName: "ts sdk" });
  const admin = createKairosClient(url!, su.accessToken);
  await admin.queues.createQueue({ name: "ts", weight: 1, backoffBaseMs: 50, backoffMaxMs: 200 });
  const key = await admin.auth.createApiKey({ name: "ts-worker", scope: ApiKeyScope.WORKER });

  const ok: string[] = [];
  for (let i = 0; i < 10; i++) ok.push((await admin.enqueue({ queue: "ts", kind: "echo", payload: { i } })).job!.id);
  const bad = (await admin.enqueue({ queue: "ts", kind: "explode", payload: {}, maxAttempts: 5 })).job!.id;

  const w = new Worker({ url: url!, token: key.secret, queues: ["ts"], concurrency: 4, drainTimeoutMs: 2_000 })
    .handle("echo", (t) => ({ doubled: (t.payload.i as number) * 2 }))
    .handle("explode", () => { throw new PermanentError("card declined"); });
  const run = w.run();

  const deadline = Date.now() + 40_000;
  const state = async (id: string) => (await admin.jobs.getJob({ id })).job!.state;
  for (;;) {
    const states = await Promise.all([...ok, bad].map(state));
    if (states.slice(0, ok.length).every((s) => s === JobState.SUCCEEDED) && states[ok.length] === JobState.DEAD) break;
    if (Date.now() > deadline) assert.fail(`jobs did not finish: ${states.map((s) => JobState[s]).join(",")}`);
    await new Promise((r) => setTimeout(r, 200));
  }
  w.stop();
  await run;

  const j = (await admin.jobs.getJob({ id: ok[3]! })).job!;
  assert.deepEqual(j.result, { doubled: 6 });
  const dead = (await admin.jobs.getJob({ id: bad })).job!;
  assert.equal(dead.attempts, 1, "a permanent error must not be retried");
  assert.match(dead.lastError, /card declined/);
});
