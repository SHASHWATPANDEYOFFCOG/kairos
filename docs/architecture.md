# Kairos architecture

Kairos runs delayed, recurring and multi-step work across a cluster in which any node can die at any moment, without losing a job or running one job twice at the same time. When a job does die, Kairos explains the failure with an answer grounded in past failures, runbooks and operator notes. The AI layer can propose actions, but it never changes job state itself.

This document describes how the system is built. Code comments refer to its sections as `architecture §n`.

## 1. Problem and scope

Background work (charging cards, sending receipts, rendering reports, delivering webhooks) usually starts life as cron on one box: a single point of failure. A naive queue spread over several boxes runs jobs twice during network blips or GC pauses, loses jobs when a worker crashes, and lets one noisy tenant starve the rest. When a job fails, the knowledge needed to fix it is scattered across runbooks, chat threads and somebody's memory.

| Kairos does | Kairos deliberately does not |
|---|---|
| Jobs with delay, priority, retries, exponential backoff with full jitter, deadlines, idempotency keys and concurrency keys | Code-as-workflow replay in the style of Temporal |
| Queues with weights, concurrency limits and rate limits; fair sharing between tenants | Multi-region active-active |
| Partitioned scheduling with leases and fencing epochs | Autonomous AI actions of any kind |
| Pull-based worker protocol with heartbeats; Go and TypeScript SDKs; a first-party worker for HTTP callbacks | A second stateful system next to PostgreSQL |
| Exactly-once cron with time zones and misfire policies, parsed by a hand-written parser | |
| DAG workflows with task, sleep and branch nodes, fan-out and fan-in, `fail_fast` and `continue` policies | |
| A dead-letter view with filtered bulk replay | |
| Failure fingerprinting, AI triage, a read-only Ops Copilot, hybrid retrieval over runbooks and notes, and natural-language cron drafts | |

## 2. Technology

| Layer | Choice | Why |
|---|---|---|
| Server | Go, one `kairos-server` binary run as N identical replicas | Goroutines suit timers, long polls and heartbeats; the race detector catches concurrency bugs |
| RPC | ConnectRPC (connect-go v2) and Protocol Buffers managed by Buf | One schema serves gRPC for SDKs and JSON over HTTP for curl and the dashboard |
| Database | PostgreSQL 18 with pgx/v5, sqlc and goose; LISTEN/NOTIFY; `uuidv7()`; row-level security | ACID state transitions, `SKIP LOCKED`, partial indexes and one system to operate ([ADR-001](adr/001-postgres-only.md)) |
| Vectors and text search | pgvector (HNSW, cosine) and `tsvector` with GIN in the same database | Retrieval joins directly to tenants and RLS; one backup, one transaction boundary |
| LLM | A provider interface. Implementations: Anthropic through the official Go SDK, and an in-process local provider that needs no network | Works offline and in tests; an external provider is a per-tenant opt-in |
| Embeddings | Voyage AI (`voyage-3.5`, 1024 dimensions) or a deterministic feature-hashing embedder | A fixed dimension keeps one HNSW index |
| Cron | Hand-written lexer and recursive-descent parser; `robfig/cron/v3` used only in tests as a differential oracle ([ADR-007](adr/007-hand-written-cron-parser.md)) | |
| Dashboard | Next.js 16 (App Router, Cache Components), React 19, Tailwind CSS 4, TanStack Query | |

Not used, on purpose: Redis, Kafka, etcd, ZooKeeper, Raft libraries, a separate vector database, Elasticsearch, and agent frameworks. The retrieval and tool loop are small enough to read in one sitting.

## 3. Architecture

Every `kairos-server` replica is identical. Jobs hash into 64 partitions. Each partition is leased to exactly one node at a time, and only that node promotes its due jobs, fires its cron schedules and dispatches its ready jobs. Workers keep one long-poll stream open to every node. Every ownership-dependent write carries the partition's epoch, so a node that has lost its lease cannot act.

```mermaid
flowchart LR
  C[Apps via SDK or HTTP] -->|Enqueue, StartWorkflow| N1[kairos-server 1]
  C --> N2[kairos-server 2]
  N1 <-->|leases, jobs, NOTIFY, pgvector| PG[(PostgreSQL + pgvector)]
  N2 <--> PG
  WK[Workers via Go / TS SDK] -->|Poll, Heartbeat, Complete, Fail| N1
  WK --> N2
  KW[kairos-worker: http.request] -->|Poll| N1
  KW --> N2
  KW -->|HTTPS, SSRF-guarded, HMAC-signed| EXT[Callback URLs]
  N1 -->|triage, Copilot, drafts via the LLM gateway| LLM[LLM / embedding provider]
  UI[Next.js dashboard] -->|Connect JSON| N1
```

### Inside one node

```mermaid
flowchart TB
  API[RPC handlers + interceptors: auth, roles, tenancy, request ids] --> SVC[Job, Queue, Cron, Workflow, Cluster, AI services]
  PM[Partition manager: acquire, renew, release] --> OWN[Owned partitions + epochs]
  OWN --> TW[Timing wheel: next 60 s of scheduled jobs]
  OWN --> CR[Cron firer]
  TW -->|promote to ready, fenced| FS[Fair scheduler: weighted DRR + token buckets]
  FS -->|lease to a polling worker, fenced| DP[Dispatcher]
  DP --> LT[Lease tracker: heartbeat extension, expiry scan]
  SVC --> DAG[DAG advancer: decrement children, evaluate branches, skip]
  SVC --> EV[job_events + cluster_events, same transaction]
  SVC --> AIW[AI worker: drains the _ai.triage queue]
  AIW --> GW[LLM gateway: enabled, budget, redact, cache, breaker, meter]
```

### Job lifecycle

```mermaid
stateDiagram-v2
  [*] --> scheduled: Enqueue
  [*] --> blocked: DAG node with parents
  blocked --> scheduled: parents done, one succeeded, edge taken
  blocked --> skipped: no parent succeeded or edge not taken
  scheduled --> ready: run_at reached (owner node, fenced)
  ready --> leased: dispatched (fenced)
  scheduled --> succeeded: sleep node elapsed (fenced)
  leased --> succeeded: Complete
  leased --> scheduled: Fail or lease expired, attempts left
  leased --> dead: attempts exhausted or non-retryable
  scheduled --> cancelled: Cancel or deadline passed
  ready --> cancelled: Cancel
  blocked --> cancelled: run cancelled by fail_fast
  dead --> scheduled: RetryJob / ReplayDeadJobs
```

### Components

| Component | Responsibility |
|---|---|
| RPC layer | Authentication, the minimum-role table (unknown procedures are denied), tenancy, request ids; every request transaction sets `app.tenant_id` |
| Membership | Node heartbeats every 2 s; live nodes are those seen in the last 6 s |
| Partition manager | Acquires and renews partition leases every 2 s with a 10 s TTL using rendezvous hashing over live nodes; releases on shutdown; keeps a local safety deadline |
| Timing wheel | Holds the next 60 s of scheduled jobs for owned partitions; refills every 5 s and on `NOTIFY` |
| Fair scheduler | Picks the next (tenant, queue) flow by weighted deficit round robin, honouring concurrency and rate limits |
| Lease tracker | Extends job leases on heartbeat; returns expired leases to `scheduled` with backoff, or marks the job `dead` |
| Cron firer | Computes due fire times for owned schedules and inserts each one exactly once |
| DAG advancer | When a parent finishes, updates its children in the same transaction |
| Event writer | `job_events` for every state transition and `cluster_events` for ownership changes, in the same transaction as the change |
| kairos-worker | First-party worker built on the Go SDK; runs `http.request` jobs |
| AI worker | Runs inside each server; leases `_ai.triage` jobs through the normal scheduler and writes triage rows |

## 4. Database

`jobs` holds one row per job with its state, timing, lease token and partition, plus partial indexes that each serve one hot query. Migrations live in `db/migrations`; queries in `db/queries` are compiled by sqlc into `internal/store/q`.

### Roles and row-level security

- `kairos_api` serves request paths: handlers, Copilot tools and retrieval. RLS is enforced. Every request transaction calls `set_config('app.tenant_id', $1, true)`, which is transaction-local, so a pooled connection cannot carry one tenant's id into another tenant's request. Policies read `tenant_id = app_tenant()`; global documents use `tenant_id IS NULL`.
- `kairos_scheduler` serves the partition-owned loops, which span tenants by nature. It has `BYPASSRLS`, and every write it makes is fenced.
- `kairos_migrator` owns the schema.
- API keys and refresh tokens are looked up through `SECURITY DEFINER` functions, so authentication works before a tenant is known without giving `kairos_api` unscoped reads.

An integration test runs a handler-style query with the `WHERE tenant_id` removed and shows that RLS still returns zero foreign rows ([ADR-006](adr/006-rls-and-a-bypassrls-scheduler.md)).

### Constraints that carry guarantees

| Constraint | Guarantee |
|---|---|
| Unique idempotency key per tenant and queue | Enqueueing twice returns the original job with `deduplicated = true` |
| Partial unique index on leased jobs per concurrency key | The database refuses a second concurrent lease for the same key; the dispatcher skips that job |
| `cron_fires` primary key | Two nodes racing to fire the same schedule time: one insert wins, the other does nothing |
| `queues.inflight` updated with `WHERE inflight < max_concurrency` | A global per-queue concurrency limit across nodes |
| `partitions.epoch` | Every fenced write checks that its epoch is still current |
| `job_events` written with each transition | The timeline can never disagree with the job row |
| `rag_documents.content_hash` | Re-ingesting an unchanged document costs no embedding calls |
| `failure_fingerprints` unique `(tenant, kind, fingerprint)` | Concurrent triage of identical failures updates one row |
| `job_triage.job_id` primary key and idempotency key `triage:<job_id>` | A triage job retried after a crash produces one triage |

## 5. API

The API is a set of Protocol Buffer services in `proto/kairos/v1`, served by ConnectRPC. The same handler speaks gRPC and JSON over HTTP, so everything works from curl:

```bash
curl -X POST http://localhost:8080/kairos.v1.JobService/Enqueue \
  -H 'Authorization: Bearer kr_live_…' -H 'Content-Type: application/json' \
  -d '{"queue":"emails","kind":"email.send","payload":{"to":"a@example.com"},
       "idempotencyKey":"receipt-o_781","concurrencyKey":"customer-42"}'
```

| Service | RPCs |
|---|---|
| AuthService | Signup, Login, Refresh, Logout, CreateApiKey, ListApiKeys, RevokeApiKey, RotateSigningSecret |
| JobService | Enqueue, EnqueueBatch (≤ 500), GetJob, ListJobs, CancelJob, RetryJob, ListAttempts, ListJobEvents, ListDeadJobs, ReplayDeadJobs (dry run, ≤ 10,000) |
| QueueService | CreateQueue, UpdateQueue, PauseQueue, ResumeQueue, ListQueues, GetQueueStats |
| CronService | CreateSchedule, UpdateSchedule, PauseSchedule, DeleteSchedule, ListSchedules, PreviewSchedule |
| WorkflowService | RegisterWorkflow, StartWorkflow, GetWorkflowRun, CancelWorkflowRun, ListWorkflows, ListRuns |
| WorkerService | Poll (server streaming), Heartbeat, Complete, Fail, GetSigningSecret |
| ClusterService | ListNodes, ListPartitions, ListClusterEvents, ListWorkers |
| AiService | Settings and usage, GetTriage, SubmitTriageFeedback, ListFailureGroups, GetFailureGroup, CreateIncidentNote, SearchKnowledge, ListDocuments, UpsertDocument, DraftSchedule, AskCopilot, ListCopilotSessions, GetCopilotSession |

Rules:

- Complete and Fail echo the lease token. A stale token (the job was leased again elsewhere) returns `failed_precondition` and the result is discarded. This is the worker's half of fencing.
- The SDKs discover nodes with ListNodes and keep one Poll stream per node.
- Errors use Connect codes; every message ends with the request id, which is also returned in the `Kairos-Request-Id` header.
- Roles are `viewer`, `developer` and `admin`. API keys have scopes: full, `worker` (WorkerService only) and `ingest` (UpsertDocument only). Keys can never call AuthService.
- `GET /healthz`, `GET /readyz` (database reachable) and `GET /metrics`.

## 6. Scheduling algorithms

The pure logic of each algorithm lives in its own package and is property-tested with `rapid`.

### 6.1 Partition ownership

Every node heartbeats into `nodes` every 2 s. For partition `p`, the desired owner is the live node with the highest `hash(node_id, p)` (rendezvous hashing), so adding or removing a node moves only about 1/N of the partitions. A node acquires partitions it desires and releases partitions it no longer desires.

```sql
-- acquire: only if the partition is free or expired; bumps the fencing epoch
UPDATE partitions
SET owner_node = $me, epoch = epoch + 1, lease_expires_at = now() + interval '10 seconds'
WHERE id = $p AND (owner_node IS NULL OR lease_expires_at < now())
RETURNING epoch;
-- renew every 2 s: zero rows means ownership is lost
UPDATE partitions SET lease_expires_at = now() + interval '10 seconds'
WHERE id = $p AND owner_node = $me AND epoch = $epoch;
```

Locally, a lease counts as valid only until the last successful renewal + 10 s − 2 s, measured on Go's monotonic clock, so a paused node stops acting before the database lease expires. Lease times come from the database clock, not the node's ([ADR-004](adr/004-database-time-for-leases.md)).

### 6.2 Fencing

A paused node (GC, VM freeze, network partition) can wake up believing it still owns a partition. Every write that depends on ownership first takes `FencePartition`, a `FOR SHARE` lock on the partition row that matches only this node's current epoch. If it matches nothing, the transaction writes nothing. Dispatch increments `attempts`, which becomes the lease token that Complete and Fail must echo. Rejected fenced writes are counted in `kairos_fenced_write_rejections_total` ([ADR-002](adr/002-row-leases-and-fencing.md)).

### 6.3 Timing wheel

A hierarchical timing wheel (100 ms ticks, 60 s horizon) holds upcoming jobs for owned partitions, with O(1) insertion and expiry. It refills from the due-jobs index every 5 s and when a `NOTIFY` announces a job inside the horizon. Deadlines round up to a tick and only past ticks are processed, so a timer is late by less than one tick and never early. Losing a partition drops its timers.

### 6.4 Weighted fair dispatch

Each (tenant, queue) with ready jobs is a flow. Deficit round robin adds `weight × quantum` to a flow's credit each round, and a flow dispatches while its credit covers a job. Before leasing, the same transaction runs `UPDATE queues SET inflight = inflight + 1 WHERE id = $q AND inflight < max_concurrency AND NOT paused`. Per-queue rate limits use a token bucket per node, sized to the node's share of partitions. System queues such as `_ai.triage` go through the same scheduler, so one tenant's burst of failures cannot take another tenant's share.

### 6.5 Leases, retries and the dead-letter queue

The SDK heartbeats every `timeout / 3`. Owners scan for expired leases every second. An expired lease goes back to `scheduled` with backoff, or to `dead` once `attempts >= max_attempts`. Backoff is exponential with full jitter between the queue's `backoff_base_ms` and `backoff_max_ms`. A passed `deadline` cancels instead of retrying, and Fail with `retryable = false` goes straight to `dead`. RetryJob and ReplayDeadJobs give a job a fresh retry budget while attempt numbers keep increasing, so the attempt history and lease tokens stay unambiguous ([ADR-015](adr/015-retry-resets-budget-not-attempt-numbers.md)).

### 6.6 Exactly-once cron

`internal/cron` contains a lexer and recursive-descent parser for 5-field expressions (lists, ranges, steps, month and day names) and macros (`@hourly`, `@daily`, `@weekly`, `@monthly`, `@yearly`). It computes next fire times in a `time.Location`. Property tests compare it with `robfig/cron/v3` on random expressions; the intended differences are listed in `differences_test.go`.

For owned schedules with `next_fire_at <= now()`, the misfire policy decides which times fire: `skip` (only the latest, if within a minute), `fire_once` (one catch-up run) or `fire_all` (every missed time, at most 100). Each fire time is inserted into `cron_fires … ON CONFLICT DO NOTHING` in a fenced transaction, and the job is created only if that row was inserted.

DST: a local time that does not exist (spring forward) fires at the first instant after the gap; a local time that occurs twice (fall back) fires once, at its first occurrence.

### 6.7 DAG workflows

A definition is a set of `task`, `sleep` and `branch` nodes with `depends_on` edges and optional `when` conditions on edges that leave a branch.

- **Registration** rejects cycles with the cycle path (three-colour DFS), stores a topological order (Kahn), caps the size at 500 nodes and parses every `when` expression.
- **Branch expressions** use a small language with its own parser: `$.<node>.result.<path> (==|!=|<|>|in) <literal>`, combined with `&&`, `||` and parentheses.
- **StartWorkflow** inserts every node job and edge in one transaction. Nodes without parents are `scheduled`; the rest are `blocked` with `pending_deps` set to their in-degree.
- **Advancement** happens in the transaction in which a parent succeeds or is skipped: each child's `pending_deps` drops by one, and `succeeded_parents` grows if that parent succeeded and its edge was taken. A child at zero pending parents is scheduled if any parent succeeded, and skipped otherwise, recursively ([ADR-013](adr/013-dag-join-semantics.md)).
- **Sleep nodes** never reach a worker. When the owner promotes a due sleep job, it goes straight to `succeeded`, so sleeps of days survive any restart.
- **Failure**: under `fail_fast` a dead job cancels the rest of the run; under `continue` only its descendants.

`examples/workflows` has `settlement` (fan-out and fan-in) and `dunning` (charge → branch → sleep → retry → email → escalate).

### 6.8 HTTP callbacks

Jobs of kind `http.request` run in `kairos-worker`, never in the server.

- **SSRF guard.** The dialer's `Control` hook checks the actual IP being dialled and rejects loopback, private, link-local (including `169.254.169.254`), CGNAT, multicast and unspecified addresses, IPv6 ULA and their IPv4-mapped forms. Because the check runs at connect time, DNS rebinding between a check and the connection does not help an attacker. Redirects are re-checked on every hop (at most 3); only `http` and `https` are allowed; responses are capped at 1 MB ([ADR-014](adr/014-ssrf-strategy.md)).
- **Signing.** `Kairos-Signature: t=<unix>,v1=<hex HMAC-SHA256(secret, t + "." + body)>` with a per-tenant secret. RotateSigningSecret keeps the previous secret valid for 24 hours. [webhooks.md](webhooks.md) shows how a receiver verifies it.

## 7. AI operations layer

### 7.1 Principles

1. **Read-only.** No AI component has a write path to scheduler state. Copilot tools only read; a proposed change appears as an action card that runs only when a person clicks it, through the normal RPC, with that person's credentials and role.
2. **Grounded or silent.** Every claim about the system cites an object retrieved while producing the answer. Citations are checked on the server; invalid ones are replaced by a visible "unverified reference removed" marker and counted.
3. **Untrusted content stays data.** Error messages, payloads, notes and documents reach the model inside tagged blocks marked untrusted, with `<` and `>` neutralised so they cannot close a tag.
4. **The core never depends on AI.** With AI disabled, the provider down or the budget spent, scheduling is unaffected ([ADR-012](adr/012-read-only-ai-with-action-cards.md)).

### 7.2 Knowledge corpus

The runbooks in `docs/runbooks` and the ADRs in `docs/adr` are compiled into the server binary and ingested as global documents at start-up. Tenants add their own Markdown through UpsertDocument (or an `ingest`-scoped API key), and incident notes are indexed as documents of their own. Documents are split into heading-aware chunks of about 400 words with 60 words of overlap.

### 7.3 Ingestion

Ingestion hashes the title, body and embedding model. An unchanged document is skipped; a changed one is re-chunked and re-embedded, and its chunks are replaced in one transaction.

### 7.4 Hybrid retrieval

Each query runs two searches over the tenant's documents plus the global ones, both under RLS: the vector top 50 (pgvector HNSW, cosine) and the full-text top 50 (`ts_rank_cd`, with the query's terms ORed). Reciprocal Rank Fusion with k = 60 combines them without normalising scores across methods ([ADR-011](adr/011-hybrid-retrieval-with-rrf.md)). Panels that ask "what explains this failure?" keep one chunk per document, and with the hash embedder they also require shared words, because its nearest neighbours are noise otherwise.

### 7.5 Failure fingerprinting

`internal/ai/fingerprint` normalises an error's first line: it lowercases it and replaces timestamps, UUIDs, e-mail addresses, URL paths (keeping the host), IPs, quoted strings, numbers, long hex strings and prefixed object ids (`cus_0042`) with placeholders. `fingerprint = sha256(kind + "\n" + signature)`. Identical failures group for free, and an embedding of the signature finds similar groups.

### 7.6 Automatic triage

When a job dies, the same transaction enqueues an `_ai.triage` job (idempotency key `triage:<job_id>`) if the tenant has AI enabled. Jobs of `_ai.` kinds are never triaged themselves. The AI worker inside the server then:

1. upserts the failure fingerprint and embeds its signature;
2. reuses a recent helpful triage of the same fingerprint, if one exists, without calling the model;
3. otherwise gathers evidence: similar failure groups, incident notes on them, the job's attempts, related knowledge chunks, and payload fields the tenant allow-listed;
4. asks the model to answer through a strict `submit_triage` tool (summary, suspected cause, confidence, citations);
5. validates the citations and stores the triage.

Operators vote triages helpful or not, and the votes decide reuse.

### 7.7 Ops Copilot

AskCopilot runs a tool loop (at most 8 steps, 30 s) over read-only tools: `get_job`, `list_dead_jobs`, `queue_stats`, `cluster_status`, `search_knowledge`, `get_workflow_run` and `propose_action`. Each tool calls the existing services in-process under the asking user's role and RLS, and its result is wrapped in an untrusted `<tool_result>` block. `propose_action` can only target an object a tool returned in this answer, and it maps to a fixed procedure, role and request body (retry or cancel a job, pause or resume a queue, replay a failure group). API keys cannot use the Copilot; it needs a person.

### 7.8 Natural-language cron drafts

DraftSchedule turns phrases such as "every weekday at 9:30am IST" into a cron expression, time zone, misfire policy, explanation and stated assumptions. A deterministic parser (`internal/ai/nlcron`) handles common phrasing offline. When the tenant allows an external model, the model proposes through a strict tool, gets one repair attempt, and falls back to the parser. Either way, the server validates the expression with its own cron parser and returns the next five fire times. Nothing is saved until a person creates the schedule.

### 7.9 LLM gateway

Every model call goes through `internal/ai/llm.Gateway`, which applies, in order: the tenant's enabled switch, the monthly token budget, redaction of secrets and personal data, a response cache (7 days, keyed by a hash of the request), a circuit breaker (5 consecutive failures open it for 30 s), a 45 s timeout, and a usage row with tokens and estimated cost. Without an external provider, or for tenants that have not allowed one, the local provider answers through the same tool protocol, so the whole pipeline also runs offline.

| Setting | Default |
|---|---|
| Fast model (triage) | `claude-haiku-5-5` |
| Smart model (Copilot, drafts) | `claude-sonnet-5-5` |
| Refusals | Server-side fallbacks enabled for the Sonnet and Opus models |
| Monthly budget | 2,000,000 tokens per tenant |

## 8. Reliability

### Invariants

`chaosctl` creates a fresh database, starts several `kairos-server` processes (each behind its own Postgres proxy), worker processes and a load generator, then injects faults on a schedule derived only from a seed: `kill -9` a node and restart it, pause a node's scheduler, add 500 ms of database latency or cut the database for one node, and kill workers mid-job. When the faults stop and the system goes quiet, it runs one SQL file per invariant from `chaos/invariants`:

1. **No overlapping execution.** No two attempts of one job overlap in time unless the earlier lease had expired, and then its result was rejected.
2. **No lost jobs.** Every job reaches a terminal state.
3. **Exactly-once cron.** Each due fire time appears once in `cron_fires` and produced one job.
4. **Fenced writes only.** No scheduler transition was made under a stale epoch.
5. **DAG correctness.** No child started before its parents finished with at least one success, and no skipped node ran.

### Failure handling

| Failure | Behaviour |
|---|---|
| Node crash | Its partition leases expire within 10 s; survivors acquire them with new epochs; its jobs' leases expire and retry with backoff |
| Node paused | On waking, renewal fails or fenced writes match nothing; the node drops that partition's state |
| Node cut off from Postgres | Stops acting at its local safety deadline, before the database lease expires |
| Worker crash | Heartbeats stop, the job's lease expires and it retries with the same idempotency key |
| Late result from a worker whose lease expired | Rejected with `failed_precondition`; the result is discarded |
| Callback endpoint down | Retries with jitter until `max_attempts`, then `dead`, triage and replay once fixed |
| LLM provider down or rate-limited | Triage jobs back off and retry; the breaker opens; scheduling is unaffected |
| Budget exhausted | AI calls return `resource_exhausted`; triage records the reason; scheduling is unaffected |
| Shutdown (SIGTERM) | The node stops accepting polls, releases its partitions so peers take over at once, and drains |

## 9. Security

| Threat | Control |
|---|---|
| Cross-tenant access | The tenant comes only from the API key or JWT; handlers filter by tenant and RLS enforces it again |
| SSRF through callbacks | Connect-time IP checks, per-hop redirect checks, scheme allow-list, response caps |
| Callback spoofing | Timestamped HMAC-SHA256 signatures with rotating per-tenant secrets |
| Oversized or hostile payloads | 256 KB cap and JSON validation; the server never executes payloads |
| Worker impersonation | Worker-scoped keys; lease tokens stop a worker from completing a job it no longer holds |
| Abuse | Per-key enqueue rate limit, queue concurrency caps, 500-node DAGs, 1-minute minimum cron interval, 10,000-job replay cap |
| Indirect prompt injection | Untrusted-content blocks, no write tools, human-confirmed action cards, citation validation, plain-text rendering of model output |
| Data sent to a model provider | Off by default per tenant; payload fields only if allow-listed one by one; `payload_sensitive` jobs never sent; redaction before every call; usage rows store metadata, never prompts |
| Cross-tenant retrieval | Retrieval and tools run as `kairos_api` under RLS; tested with two tenants and near-identical documents |
| Authentication | argon2id passwords and API-key secrets; 15-minute JWTs; rotating refresh sessions in an HttpOnly cookie with reuse detection |
| Audit | `audit_log` rows for configuration, key and AI-setting changes |

## 10. Dashboard

`apps/web` is a Next.js console that calls the API through same-origin rewrites, so the refresh cookie stays first-party and no CORS policy is needed.

| Page | Shows |
|---|---|
| Cluster | Live nodes, partition ownership grid, backlog, in-flight work, lease events |
| Queues, Jobs, Dead letters | Depth by state, filtering, job timeline and attempts, grouped replay with a dry run |
| Schedules | Schedules with next fire times in both zones; editor with live preview, DST warnings and plain-English drafts |
| Workflows | Definitions, runs and a DAG view of each run |
| Workers | Connected workers and what they are running |
| Failure groups | Fingerprint groups with daily counts, latest triage, similar failures, notes and runbooks |
| Copilot | Conversations with tool-call disclosure, citations and confirmable action cards |
| Knowledge | Hybrid search with per-method ranks, and document upload |
| Settings | API keys, callback signing secret, AI switches, budget and usage by feature |

Model output is rendered as plain text with citation chips; nothing it returns is interpreted as HTML or Markdown.

## 11. Configuration

| Variable | Used by | Default |
|---|---|---|
| `DATABASE_URL_API`, `DATABASE_URL_SCHEDULER` | server | required |
| `DATABASE_URL_MIGRATOR` | kairos-migrate | required |
| `JWT_SIGNING_KEY` | server | required (32+ bytes) |
| `HTTP_ADDR`, `NODE_ID`, `RPC_ADVERTISE_ADDR` | server | `:8080`, `<host>-<pid>`, `http://localhost:8080` |
| `PARTITION_LEASE_SECONDS`, `PARTITION_RENEW_SECONDS` | server | 10, 2 |
| `WHEEL_TICK_MS`, `WHEEL_HORIZON_SECONDS` | server | 100, 60 |
| `ENQUEUE_RATE_PER_KEY` | server | unlimited; enqueues per second per API key |
| `INSECURE_COOKIES` | server | `false`; set `true` for plain-HTTP local development |
| `AI_DISABLED` | server | `false` |
| `AI_PROVIDER` or `ANTHROPIC_API_KEY` | server | local provider |
| `AI_MODEL_FAST`, `AI_MODEL_SMART` | server | `claude-haiku-5-5`, `claude-sonnet-5-5` |
| `VOYAGE_API_KEY`, `VOYAGE_MODEL` | server | hash embedder; `voyage-3.5` |
| `KAIROS_URL`, `KAIROS_TOKEN`, `KAIROS_QUEUES`, `CONCURRENCY` | kairos-worker | |

With `AI_PROVIDER=anthropic` the Anthropic SDK reads its credentials the usual way: `ANTHROPIC_API_KEY`, or a profile created with `ant auth login`.

## 12. Repository layout

```
cmd/            kairos-server, kairos-worker, kairos-migrate, kairos-demo, chaosctl
internal/       scheduler, partition, timingwheel, fairsched, leases, cron, dag, jobs,
                httpexec, callback, auth, tenancy, store (sqlc), rpc, ai/*, e2e
proto/          kairos/v1 service definitions
db/             migrations, sqlc queries, Postgres init scripts
sdk/go, sdk/ts  worker and client SDKs
apps/web        dashboard
chaos/          invariant SQL
docs/           this document, ADRs, runbooks, webhook verification
examples/       Go and TypeScript workers, workflow definitions
```

## 13. Testing

| Layer | How |
|---|---|
| Pure algorithms | Table tests and `rapid` property tests: the cron parser against robfig, DAG runs never schedule a child early, DRR shares converge to weights, rendezvous moves only a departed node's partitions, timers fire once and never early, fingerprints are stable under substitution, redaction removes every seeded secret, chunks never exceed their cap |
| Database | Integration tests (`-tags=integration`) create a fresh database per test: RLS isolation, every RPC, rotating refresh sessions, triage, Copilot, budgets |
| End to end | `internal/e2e` starts real nodes and workers in-process: failover, fencing, cron, DAGs, callbacks, and triage of jobs killed by `Fail` and by lease expiry |
| Chaos | `chaosctl run -seed N` with the invariant SQL in `chaos/invariants` |
| Dashboard | ESLint (with the React compiler rules) and a production build in CI |

CI (`.github/workflows/ci.yml`) runs `buf lint` and checks that generated code is current, `go vet`, golangci-lint, `go test -race`, the integration suite against PostgreSQL 18 with pgvector, and the dashboard's lint and build.

## 14. Deployment

Each replica needs only PostgreSQL. Run one `kairos-migrate up`, then any number of `kairos-server` replicas with distinct `NODE_ID`s behind a load balancer; workers connect to any node and discover the rest. Start-up order does not matter: a new node takes over its share of partitions within a lease period. To grow, the first limits are the per-queue `inflight` row and the single database; the partition count can grow by migration, and tenant groups can be sharded across databases behind a routing layer.

## 15. Limits

- Postgres is the only stateful dependency. That is the point, and it is also the ceiling: a single primary bounds throughput.
- Per-queue rate limits are approximate across nodes (each node holds a share of the bucket).
- The local AI provider is rule-based. It keeps the pipeline working offline and in tests, but answers from a hosted model are far better.
- AI answers can still be wrong. Citations prove where a claim came from, not that the reasoning is right; the panels say so and nothing acts without a person.
