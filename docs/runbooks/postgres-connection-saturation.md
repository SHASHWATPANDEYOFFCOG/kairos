# Postgres connection saturation

Requests and scheduler loops wait for database connections, or Postgres refuses new ones.

## Symptoms
- Errors like `FATAL: sorry, too many clients already` or `remaining connection slots are reserved` in node logs.
- RPCs return `UNAVAILABLE` or time out. Enqueue latency jumps.
- `partition_renew_failed` events appear, followed by partition moves (see `partition-flapping.md`).
- `pg_stat_activity` shows many `idle in transaction` sessions.

## Diagnosis
```sql
SELECT usename, state, count(*) FROM pg_stat_activity GROUP BY 1, 2 ORDER BY 3 DESC;
SELECT pid, usename, state, now() - xact_start AS xact_age, left(query, 80)
FROM pg_stat_activity WHERE state = 'idle in transaction' ORDER BY xact_age DESC LIMIT 10;
SHOW max_connections;
```
- `kairos_api` sessions come from request handlers, and `kairos_scheduler` sessions from partition loops. Each node opens two pools, so total demand is roughly `nodes x (api_pool + scheduler_pool)`, plus workers' long polls, which hold no database connection while waiting.
- Long `idle in transaction` sessions usually mean a code path holds a transaction open across a network call.

## Mitigation
- Reduce per-node pool sizes, or add a transaction-mode pooler in front of the API pool. The scheduler pool needs session features (LISTEN), so keep it direct.
- Terminate stuck sessions if they are clearly leaked: `SELECT pg_terminate_backend(pid)`.
- Raise `max_connections` only together with memory (`work_mem` x connections).

## Prevention
- Keep `idle_in_transaction_session_timeout` set (for example 30 s).
- Alert when connections exceed 80% of `max_connections`.
