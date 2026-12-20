# Cron fires late or appears to be skipped

A schedule fires later than its cron expression says, or a fire seems to be missing.

## Symptoms
- `cron_fires.fire_time` is correct, but the job's first attempt starts well after it.
- The `cron.tick`-style job for a fire time does not exist.
- `kairos_cron_fires_total` stalls on the node that owns the schedule's partition.

## How firing works
Each schedule belongs to a partition. Only that partition's owner fires it. It inserts into `cron_fires (schedule_id, fire_time)` with `ON CONFLICT DO NOTHING`, and enqueues the job only if the insert won. So a fire time can never produce two jobs, even when two nodes race during a failover.

## Diagnosis
1. Is the schedule paused, or is `next_fire_at` in the future?
   ```sql
   SELECT name, cron_expr, timezone, misfire_policy, next_fire_at, paused FROM cron_schedules WHERE name = 'nightly-settlement';
   ```
2. Was the owning partition moving? A failover delays fires by up to one lease TTL (10 s). Check `cluster_events` for the schedule's `partition_id` around the late fire.
3. Misfire policy decides what happens after downtime:
   - `fire_once` fires a single catch-up for any number of missed times.
   - `fire_all` fires every missed time.
   - `skip` drops them.

   A "missing" fire under `fire_once` or `skip` is expected behaviour.
4. DST: a wall time that does not exist (spring forward) fires at the next valid instant. A repeated wall time (fall back) fires once, at its first occurrence. `PreviewSchedule` shows DST notes for the next fires.

## Mitigation
- If a needed fire was skipped by policy, enqueue the job manually with the idempotency key `cron:<schedule_id>:<unix seconds>`. If the scheduler later fires it too, the key dedupes.
- If the owner is unhealthy, drain it; another node takes the partition and catches up according to the misfire policy.

## Prevention
- Use `fire_all` for schedules where every period matters (billing, settlement).
- Alert on `next_fire_at < now() - interval '1 minute'` for unpaused schedules.
