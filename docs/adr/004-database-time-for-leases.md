# ADR-004: Database time for leases, monotonic time for local deadlines

Status: Accepted

## Context
Leases compare an expiry with "now". If every node used its own wall clock, a node whose clock runs fast would steal partitions early and one whose clock runs slow would keep acting late.

## Decision
Every lease expiry is written and compared with Postgres `now()`: partition leases, job leases, `run_at` and cron due times. Nodes never write a wall-clock timestamp they computed. For the decision "may I still act?", a node uses Go's monotonic clock: last successful renewal + TTL − a 2 s safety margin.

## Alternatives considered
- **Node wall clocks with NTP.** Usually fine, but a clock step is enough to break mutual exclusion.
- **Hybrid logical clocks.** Solve a problem Kairos does not have, since all state lives in one database.

## Consequences
- Clock skew between nodes does not affect correctness, only how far ahead of the database a node's local deadline is.
- A node that cannot reach the database stops acting at its local deadline, before the database lease expires.
