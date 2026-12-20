# Partition flapping

Partitions keep changing owner even though no node was deployed, killed or scaled.

## Symptoms
- `kairos_lease_losses_total` and `kairos_lease_acquisitions_total` climb steadily on one or more nodes.
- The Cluster page shows partitions moving between nodes every few seconds; `cluster_events` fills with `partition_acquired` / `partition_renew_failed` pairs.
- Epochs in `partitions.epoch` grow much faster than the number of node restarts.
- Schedule-to-start latency spikes. Each move costs up to one lease TTL (10 s) for that partition's due jobs.

## Diagnosis
1. Count recent moves per partition:
   ```sql
   SELECT partition_id, count(*) AS moves, max(epoch) AS epoch
   FROM cluster_events WHERE kind = 'partition_acquired' AND at > now() - interval '15 minutes'
   GROUP BY partition_id ORDER BY moves DESC LIMIT 10;
   ```
2. Check membership churn. A node whose heartbeat is older than 6 s is treated as dead, and rendezvous hashing hands its partitions to others:
   ```sql
   SELECT id, heartbeat_at, now() - heartbeat_at AS age FROM nodes ORDER BY heartbeat_at;
   ```
3. Look for `partition_renew_failed` from a single node. A node that cannot renew within the 2 s renew interval usually has slow Postgres round trips (see `postgres-connection-saturation.md`) or long GC/VM pauses.
4. Compare node clocks only for logging. Kairos uses database time for leases, so clock skew is **not** a cause.

## Mitigation
- If one node is starved (CPU throttling, noisy neighbour), drain it with SIGTERM. Its partitions are released immediately, not after expiry.
- If Postgres latency is the cause, fix that first; flapping stops once renewals land within the TTL.
- As a temporary measure, raise `PARTITION_LEASE_SECONDS` (and `PARTITION_RENEW_SECONDS` proportionally) to ride out short stalls, at the cost of slower failover.

## Prevention
- Alert on `rate(kairos_lease_losses_total[5m]) > 0` for longer than 10 minutes.
- Keep the scheduler role's connection pool separate from the API pool, so a burst of API traffic cannot block renewals.

## Why it is safe even while flapping
Every ownership-dependent write is fenced with `(partition_id, epoch)`. A node that lost a partition cannot promote, dispatch or expire jobs in it, so flapping costs latency, never correctness. `kairos_fenced_write_rejections_total` shows how often that guard fired.
