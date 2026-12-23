# Kairos

[![CI](https://github.com/SHASHWATPANDEYOFFCOG/kairos/actions/workflows/ci.yml/badge.svg)](https://github.com/SHASHWATPANDEYOFFCOG/kairos/actions/workflows/ci.yml)
[![Go](https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white)](go.mod)
[![PostgreSQL](https://img.shields.io/badge/PostgreSQL-18%20%2B%20pgvector-4169E1?logo=postgresql&logoColor=white)](db/migrations)
[![Next.js](https://img.shields.io/badge/Next.js-16-000000?logo=nextdotjs&logoColor=white)](apps/web)
[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)](LICENSE)

**A distributed job scheduler that runs on nothing but PostgreSQL, with an AI operations layer that explains why jobs failed.**

Kairos runs delayed, recurring and multi-step background work across a cluster in which any node can die at any moment. It does not lose jobs, and it never runs one job twice at the same time. When a job does die, Kairos groups it with similar failures and triages it with an answer grounded in past incidents, runbooks and operator notes. The AI layer can propose actions, but a person has to confirm each one; it never changes job state itself.

![Cluster view](docs/images/cluster.png)

## Highlights

**Scheduling**
- **Partitioned, fenced scheduling.** Jobs hash into 64 partitions. Each partition is leased to one node at a time, and every ownership-dependent write carries the partition's epoch, so a node that has lost its lease cannot act ([ADR-002](docs/adr/002-row-leases-and-fencing.md), [ADR-003](docs/adr/003-partition-owned-dispatch.md)).
- **Jobs** with delay, priority, deadlines, idempotency and concurrency keys, and exponential backoff with full jitter. They are pulled by workers over long-poll streams with heartbeats and lease tokens.
- **Fair queues.** Weighted deficit round-robin across tenants and queues, with per-queue concurrency and rate limits.
- **Exactly-once cron** with time zones, DST handling and misfire policies. The cron parser is hand-written and differential-tested against `robfig/cron` ([ADR-007](docs/adr/007-hand-written-cron-parser.md)).
- **DAG workflows** with task, sleep and branch nodes, fan-out and fan-in, and `fail_fast` or `continue` policies ([ADR-013](docs/adr/013-dag-join-semantics.md)).
- **HTTP callbacks** through a first-party worker. It is SSRF-guarded at connect time and on every redirect, and it signs requests with HMAC ([ADR-014](docs/adr/014-ssrf-strategy.md)).
- **Dead-letter queue** with filtered bulk replay and a dry run.

**AI operations**
- **Failure fingerprinting.** Dead jobs with the same root cause land in one group, even when their messages differ by ids, emails or numbers.
- **Automatic triage.** Every dead job gets a cause, a confidence level and next steps, with each claim cited against similar failures, runbooks and notes.
- **Ops Copilot.** A read-only assistant that looks things up with the operator's permissions and offers actions as cards a person confirms ([ADR-012](docs/adr/012-read-only-ai-with-action-cards.md)).
- **Hybrid retrieval.** pgvector and PostgreSQL full-text search, fused with reciprocal rank fusion, all under row-level security ([ADR-011](docs/adr/011-hybrid-retrieval-with-rrf.md)).
- **Natural-language cron.** "Every weekday at 9 in Kolkata" becomes a validated draft with a live preview.

**Platform**
- **Multi-tenant by construction.** Tenancy comes from the credential only, and PostgreSQL row-level security enforces it a second time ([ADR-006](docs/adr/006-rls-and-a-bypassrls-scheduler.md)).
- **One API, two protocols.** ConnectRPC serves gRPC to the Go and TypeScript SDKs and JSON over HTTP to `curl` and the dashboard.
- **Works offline.** A local rule-based LLM provider and a hashing embedder keep the whole AI pipeline running with no network and no API key. Anthropic and Voyage AI are per-deployment options.

## Screenshots

| Failure triage | Failure group |
|---|---|
| ![Triage on a dead job](docs/images/triage.png) | ![Failure group with similar failures and runbooks](docs/images/failure-group.png) |
| **Ops Copilot** | **Dead letters** |
| ![Copilot answering with citations and an action card](docs/images/copilot.png) | ![Dead-letter view grouped by fingerprint](docs/images/dead-letters.png) |
| **Natural-language schedule drafts** | **Knowledge search** |
| ![Schedule editor drafting from plain English](docs/images/schedule-draft.png) | ![Hybrid search with per-method ranks](docs/images/knowledge.png) |

## Architecture

```mermaid
flowchart LR
  C[Apps via SDK or HTTP] -->|Enqueue, StartWorkflow| N1[kairos-server 1]
  C --> N2[kairos-server 2]
  N1 <-->|leases, jobs, NOTIFY, pgvector| PG[(PostgreSQL + pgvector)]
  N2 <--> PG
  WK[Workers via Go / TS SDK] -->|Poll, Heartbeat, Complete, Fail| N1
  WK --> N2
  KW[kairos-worker: http.request] -->|Poll| N1
  KW -->|HTTPS, SSRF-guarded, HMAC-signed| EXT[Callback URLs]
  N1 -->|triage, Copilot, drafts| LLM[LLM / embedding provider]
  UI[Next.js dashboard] -->|Connect JSON| N1
```

Every `kairos-server` replica is identical, and PostgreSQL is the only stateful dependency: there is no Redis, Kafka, etcd or separate vector database ([ADR-001](docs/adr/001-postgres-only.md)). Lease deadlines use database time, so clock skew between nodes cannot cause two owners ([ADR-004](docs/adr/004-database-time-for-leases.md)).

The full design is in **[docs/architecture.md](docs/architecture.md)**: data model, RLS roles, the scheduling algorithms, the AI pipeline, reliability invariants, the threat model and limits.

## Tech stack

| Layer | Technology |
|---|---|
| Server | Go 1.27, connect-go, Protocol Buffers (Buf) |
| Database | PostgreSQL 18, pgvector (HNSW), `tsvector`/GIN, pgx/v5, sqlc, goose |
| AI | Anthropic Go SDK (`claude-haiku-5-5` for triage, `claude-sonnet-5-5` for Copilot and drafts), Voyage AI embeddings, local fallbacks |
| Dashboard | Next.js 16 (App Router, Cache Components), React 19, Tailwind CSS 4, TanStack Query |
| SDKs | Go (`sdk/go`), TypeScript (`sdk/ts`) |
| Testing | `rapid` property tests, per-test databases, in-process cluster tests, seeded chaos runs |

## Quick start

Requirements: Go 1.27+, Node 24 with pnpm, Docker, and GNU make.

```sh
make up        # PostgreSQL 18 + pgvector in Docker
make migrate   # apply the schema
make server    # kairos-server on :8080                  (terminal 1)
make web       # dashboard on http://localhost:3000       (terminal 2)
make demo      # seed a demo tenant with live traffic    (terminal 3)
```

Sign in at <http://localhost:3000> as `demo@kairos.dev` with the password `kairos-demo-password`. The demo creates the "Acme Payments" tenant with four queues, the settlement and dunning workflows, and a weekly schedule. It then runs a worker for 90 seconds, with realistic failures: bounced emails, declined cards and a broken report template. Those failures feed the failure groups, triage and Copilot.

To run a cluster, start more servers with distinct `NODE_ID` and `HTTP_ADDR` values. Workers discover every node by themselves.

### Write a worker

```go
import kairos "github.com/shashwatpandeyoffcog/kairos/sdk/go"

w := kairos.NewWorker(kairos.WorkerOptions{
    URL:    "http://localhost:8080",
    Token:  os.Getenv("KAIROS_TOKEN"), // a worker-scoped API key
    Queues: []string{"emails"},
})
w.Handle("email.send", func(ctx context.Context, t *kairos.Task) (any, error) {
    if err := send(ctx, t.Payload); errors.Is(err, errMailboxClosed) {
        return nil, kairos.Permanent(err) // straight to the dead-letter queue, no retries
    } else if err != nil {
        return nil, err // retried with backoff
    }
    return map[string]string{"status": "sent"}, nil
})
log.Fatal(w.Run(ctx))
```

Complete examples: [examples/go-worker](examples/go-worker/main.go) and [examples/ts-worker](examples/ts-worker/worker.ts). The TypeScript SDK is documented in [sdk/ts](sdk/ts/README.md), and callback signature verification in [docs/webhooks.md](docs/webhooks.md).

### Enable a hosted model

The AI layer uses the local provider unless configured otherwise. To use Claude:

```sh
ant auth login             # or: export ANTHROPIC_API_KEY=...
AI_PROVIDER=anthropic make server
```

Server-side refusal fallbacks are enabled for the Sonnet and Opus models. Sending job data to a provider is off by default for every tenant. Payload fields go out only when they are allow-listed one by one, and everything is redacted before each call. All variables are listed in [.env.example](.env.example) and [architecture §11](docs/architecture.md#11-configuration).

## Testing

```sh
make test               # unit and property tests with -race
make test-integration   # adds the PostgreSQL suites: RLS, every RPC, triage, Copilot, budgets
make chaos SEED=7       # kill, pause and partition real nodes, then check the invariants
make lint               # go vet + golangci-lint
pnpm -C apps/web lint && pnpm -C apps/web build
```

`chaosctl` runs several real `kairos-server` processes behind fault-injecting Postgres proxies. After the faults stop, it checks five invariants in SQL:
- no overlapping execution
- no lost jobs
- exactly-once cron
- fenced writes only
- DAG correctness

CI runs Buf lint and a generated-code check, `go vet`, golangci-lint, the race-enabled unit tests, the integration suite against PostgreSQL 18 with pgvector, and the dashboard's lint and production build.

## Repository layout

```
cmd/            kairos-server, kairos-worker, kairos-migrate, kairos-demo, chaosctl
internal/       scheduler, partition, timingwheel, fairsched, leases, cron, dag, jobs,
                httpexec, callback, auth, store (sqlc), rpc, ai/*, e2e
proto/          kairos/v1 service definitions
db/             migrations, sqlc queries, Postgres init scripts
sdk/go, sdk/ts  worker and client SDKs
apps/web        dashboard
chaos/          invariant SQL
docs/           architecture, ADRs, runbooks, webhook verification
examples/       Go and TypeScript workers, workflow definitions
```

## Design decisions

| ADR | Decision |
|---|---|
| [001](docs/adr/001-postgres-only.md) | PostgreSQL is the only stateful dependency |
| [002](docs/adr/002-row-leases-and-fencing.md) | Row leases with fencing epochs |
| [003](docs/adr/003-partition-owned-dispatch.md) | Partition-owned dispatch |
| [004](docs/adr/004-database-time-for-leases.md) | Database time for lease deadlines |
| [005](docs/adr/005-always-on-job-events.md) | Always-on job events |
| [006](docs/adr/006-rls-and-a-bypassrls-scheduler.md) | Row-level security and a BYPASSRLS scheduler role |
| [007](docs/adr/007-hand-written-cron-parser.md) | A hand-written cron parser |
| [008](docs/adr/008-pgvector.md) | pgvector instead of a separate vector database |
| [009](docs/adr/009-fixed-embedding-dimension.md) | One fixed embedding dimension |
| [010](docs/adr/010-no-agent-framework.md) | No agent framework |
| [011](docs/adr/011-hybrid-retrieval-with-rrf.md) | Hybrid retrieval with reciprocal rank fusion |
| [012](docs/adr/012-read-only-ai-with-action-cards.md) | Read-only AI with human-confirmed action cards |
| [013](docs/adr/013-dag-join-semantics.md) | DAG join semantics |
| [014](docs/adr/014-ssrf-strategy.md) | SSRF defence for callbacks |
| [015](docs/adr/015-retry-resets-budget-not-attempt-numbers.md) | Replay resets the retry budget, not attempt numbers |

Operational runbooks live in [docs/runbooks](docs/runbooks). They are also part of the knowledge base that triage and Copilot cite.

## License

[MIT](LICENSE) © Shashwat Kumar Pandey
