# @kairos/sdk (TypeScript)

Typed Connect clients for every Kairos service, plus a `Worker` with the same semantics as
the Go SDK:

- one long-poll stream per live node, discovered with `ClusterService.ListNodes`
- bounded concurrency
- heartbeats every `timeout / 3`
- a lost lease aborts `task.signal`, and the worker does not report the result
- `Complete` and `Fail` carry the lease token
- `PermanentError` skips retries

```ts
import { createKairosClient, Worker, PermanentError } from "@kairos/sdk";

const admin = createKairosClient("http://localhost:8080", jwtOrApiKey);
await admin.enqueue({ queue: "emails", kind: "email.send", payload: { to: "a@example.com" } });

await new Worker({ url: "http://localhost:8080", token: "kr_wkr_...", queues: ["emails"] })
  .handle("email.send", async (t) => ({ deliveredTo: t.payload.to }))
  .run();
```

## Develop

```sh
pnpm install
pnpm generate   # buf + protoc-gen-es -> src/gen (committed)
pnpm test       # unit tests; set KAIROS_TEST_URL=http://127.0.0.1:8081 to add the live end-to-end test
```

The live test signs up a fresh tenant, creates a queue and a worker key, then runs 10 jobs and
one permanent failure through a real `kairos-server`.
