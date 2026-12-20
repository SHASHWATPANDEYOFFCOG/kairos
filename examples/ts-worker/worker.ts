// Minimal TypeScript worker. Build the SDK first (pnpm -C sdk/ts build), then:
//   KAIROS_URL=http://localhost:8080 KAIROS_TOKEN=kr_wkr_... node --experimental-strip-types examples/ts-worker/worker.ts
import { Worker, PermanentError } from "../../sdk/ts/dist/src/index.js";

const worker = new Worker({
  url: process.env.KAIROS_URL ?? "http://localhost:8080",
  token: process.env.KAIROS_TOKEN ?? "",
  queues: ["emails"],
  concurrency: 8,
  log: (level, msg, attrs) => console[level === "info" ? "log" : level](msg, attrs ?? ""),
});

worker.handle("email.send", async (task) => {
  const to = task.payload.to;
  if (typeof to !== "string") throw new PermanentError("payload.to is required");
  await new Promise((r) => setTimeout(r, 50));
  if (task.signal.aborted) throw new Error("lease lost");
  return { deliveredTo: to, attempt: task.attempt };
});

const ac = new AbortController();
process.on("SIGINT", () => ac.abort());
process.on("SIGTERM", () => ac.abort());
await worker.run(ac.signal);
