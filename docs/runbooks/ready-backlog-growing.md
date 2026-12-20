# Growing ready backlog

Jobs reach `ready` but are not dispatched fast enough, so the backlog grows.

## Symptoms
- `GetQueueStats` shows `depth_by_state.ready` rising and `oldest_ready_lag` growing.
- `kairos_jobs_dispatched_total` is flat or lower than the enqueue rate.
- Users report "jobs are stuck" or "jobs are slow to start" although nothing has failed.

## Diagnosis
1. Is anyone polling? Workers register on every Poll:
   ```sql
   SELECT id, queues, last_seen_at FROM workers WHERE last_seen_at > now() - interval '1 minute';
   ```
   No live workers for the queue means nothing can dispatch. Check worker deployments and that their API key has `worker` scope.
2. Is the queue paused? `ListQueues` shows `paused = true`. Paused queues keep accepting jobs but dispatch nothing.
3. Is a concurrency cap saturated? If `queues.inflight >= max_concurrency`, dispatch waits for completions. Long-running handlers that never heartbeat hold slots until their lease expires.
4. Is a rate limit throttling? `rate_limit_per_sec` is split across nodes by the share of partitions each owns.
5. Concurrency keys: only one job per `concurrency_key` can be leased at a time. A hot key serialises its jobs:
   ```sql
   SELECT concurrency_key, count(*) FROM jobs WHERE state = 'ready' AND concurrency_key IS NOT NULL
   GROUP BY 1 ORDER BY 2 DESC LIMIT 10;
   ```
6. Fairness: under contention, DRR gives each queue its weight's share. A low-weight queue drains slowly while heavier queues are busy. That is by design.

## Mitigation
- Scale workers, or raise worker concurrency, for the affected queues.
- Raise `max_concurrency` or `rate_limit_per_sec` if downstream systems can take it.
- Resume a paused queue with `ResumeQueue`.
- Split a hot concurrency key if the business logic allows it.

## Prevention
- Alert on `oldest_ready_lag` above your schedule-to-start objective.
- Size `max_concurrency` from measured handler throughput, not guesses.
