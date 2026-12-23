# ADR-002: Row leases with fencing epochs instead of a coordination service

Status: Accepted

## Context
Each of the 64 partitions must have at most one acting owner. Nodes can pause (GC, VM freeze, network partition) and wake up still believing they own partitions they lost.

## Decision
Ownership is a row in `partitions` with `owner_node`, `lease_expires_at` and an `epoch` that increases on every acquisition. A node renews every 2 s with a 10 s TTL. Every ownership-dependent write first takes `FencePartition` (a `FOR SHARE` lock on the row that matches only `owner_node = me AND epoch = my_epoch`), so a node that lost the lease writes nothing. Locally, a node stops acting 2 s before its lease could expire, measured on the monotonic clock.

## Alternatives considered
- **etcd leases.** Faster failure detection and a well-understood primitive, but an extra quorum system, and a lease alone still needs fencing at the storage layer, because a paused holder can act after expiry.
- **Advisory locks.** Tied to a session. A dropped connection silently releases the lock, and there is no epoch to check later writes against.

## Consequences
- Safety rests on fencing, not on timing: even if a paused node acts late, its writes match no rows. Chaos invariant 4 checks this after every run.
- Failover takes up to one lease period (10 s) plus a renewal interval.
- Lease traffic is two small updates per partition every 2 s per cluster, well within one Postgres.
