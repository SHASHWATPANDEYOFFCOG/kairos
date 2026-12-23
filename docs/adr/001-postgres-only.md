# ADR-001: PostgreSQL is the only stateful dependency

Status: Accepted

## Context
A distributed scheduler needs durable job state, coordination between nodes (who owns what), wake-ups, an audit trail and, for the AI layer, vector and full-text search. The usual answer is a stack: a database, Redis for timers, Kafka for events, etcd for leases and a vector database.

## Decision
Keep everything in PostgreSQL 18: jobs and their history, partition leases with fencing epochs, `LISTEN/NOTIFY` for wake-ups, `job_events` and `cluster_events` as the audit trail, pgvector for embeddings and `tsvector` for full-text search.

## Alternatives considered
- **Redis for due timers.** Fast, but it becomes a second source of truth that must agree with the database after every crash.
- **Kafka for run events.** Useful at a scale Kairos does not target; partition leases already order the work.
- **etcd or ZooKeeper for ownership.** Stronger primitives, but another quorum system to run and monitor (see ADR-002).
- **A dedicated vector database.** See ADR-008.

## Consequences
- One backup, one transaction boundary. A job's state change, its audit event, its DAG advance and its triage enqueue commit together or not at all.
- Recovery is "restore Postgres". There is nothing to reconcile.
- A single primary is the throughput ceiling. The first hot spots are the `queues.inflight` row of a busy queue and the dispatch index; the next step is sharding tenant groups across databases.
