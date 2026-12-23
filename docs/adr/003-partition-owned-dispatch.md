# ADR-003: Partition-owned dispatch with workers polling every node

Status: Accepted

## Context
Workers need jobs from every partition, but only the owner of a partition may lease its jobs. Routing every poll through one node would recreate a single point of failure.

## Decision
Workers keep one long-poll stream open to every live node, discovered through `ListNodes`. Each node dispatches only jobs from partitions it owns, choosing among flows with weighted deficit round robin. The lease token returned with a task is the job's attempt number, and Complete and Fail must echo it.

## Alternatives considered
- **Any node leases any job with `SKIP LOCKED`.** Simple, but every node scans every partition, fairness becomes global contention, and fencing has nothing to fence against.
- **Push to registered workers.** Needs worker addresses and health checks, and does not work for workers behind NAT.

## Consequences
- A worker connected to N nodes holds N streams. That is cheap with HTTP/2 and bounded by cluster size.
- When a partition moves, its ready jobs are served by the new owner at the worker's next poll; no work is lost.
- The SDKs carry node discovery and reconnection logic.
