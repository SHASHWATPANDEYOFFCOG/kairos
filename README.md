# Kairos

> Distributed, durable job scheduler (Go + PostgreSQL/pgvector) with a grounded, read-only AI operations layer. **Work in progress: Phase 0.** See [docs/SPEC.md](docs/SPEC.md) for the design and [docs/PROGRESS.md](docs/PROGRESS.md) for real status and test output.

## Feature status

| Feature | Status |
|---|---|
| Cron parser (5-field + macros, DST semantics, misfire planning), differential-tested against robfig/cron | Implemented and tested (pure package; no firer yet) |
| DAG validation (cycle path, topo order, limits), branch-expression language, run-advancement model | Implemented and tested (pure; no SQL advancer yet) |
| Timing wheel, weighted DRR + token bucket | Implemented and tested (pure; not wired to dispatch) |
| Rendezvous partition assignment, lease safety deadline | Implemented and tested (pure; no lease SQL yet) |
| SSRF-safe HTTP client, HMAC callback signing | Implemented and tested (no kairos-worker yet) |
| AI chunker, failure fingerprinting, redaction, citation validator | Implemented and tested (pure) |
| Retry backoff with full jitter, retry/dead/cancel decision | Implemented and tested (pure) |
| Everything else in SPEC.md (Postgres schema, RLS, RPC API, workers, SDKs, multi-node fencing, chaos, AI services, dashboard) | Designed only |

## Quick start (development)
Requires Go 1.27+, Node 24 + pnpm, Docker, and GNU make.

```sh
make up                      # Postgres 18 + pgvector (verifies the extension)
go test ./...                # unit + property tests
make test                    # same, with -race (needs a 64-bit C compiler)
pnpm -C apps/web install && pnpm -C apps/web dev
```

## Versions
Recorded in [docs/PROGRESS.md](docs/PROGRESS.md#environment).
