# CLAUDE.md — standing rules for Kairos

Kairos is a distributed, durable job scheduler (Go + PostgreSQL/pgvector) with an AI operations layer (RAG triage, Ops Copilot, NL drafts).

- **Read first, every session:** `docs/PROMPT.md` (how to work), `docs/SPEC.md` (what to build), `docs/PROGRESS.md` (where we are).
- **Work only on the current phase** in `docs/PROGRESS.md`. Plan → tests → implement → full gate → paste real output → stop for review.
- **Never claim** a test, build, benchmark or eval result you didn't run this session with the output shown. Never invent numbers.
- **SPEC.md is the contract.** To deviate, write an ADR in `docs/adr/` and wait for approval.
- **Postgres (with pgvector) is the only stateful dependency.** No Redis, Kafka, etcd, vector DB, Elasticsearch or agent frameworks without an approved ADR.
- **Fence every ownership-dependent write** with `(partition_id, epoch)`. Complete and Fail check the lease token.
- **AI is read-only.** No AI code path calls a mutating service. Writes are action cards a human confirms.
- **No live LLM calls in tests:** use the fake provider; evals in CI run in replay mode.
- **Request paths use `kairos_api` (RLS + `SET LOCAL app.tenant_id`); scheduler loops use `kairos_scheduler`.** All SQL goes through sqlc.
- **Explain new concepts** (Go, Protobuf/Connect, Postgres internals, pgvector, LLM tool use) the first time they appear; keep `docs/learning.md` updated.
- **Ask before** dropping data, editing applied migrations, force-pushing or spending money.
- **Commits:** small, Conventional Commits, tests with every behaviour change, no secrets.

## Commands
`make up` · `make down` · `make migrate` · `make generate` · `make lint` · `make test` · `make test-integration` · `make eval` · `make chaos SEED=<n>` · `make bench` · `make demo`
